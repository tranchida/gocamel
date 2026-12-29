package yamldsl

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/tranchida/gocamel"
	"go.yaml.in/yaml/v3"
)

// stepCircuitBreaker maps the Circuit Breaker EIP:
//
//	circuitBreaker:
//	  failureThreshold: 3
//	  successThreshold: 1
//	  openTimeout: 10s
//	  steps:
//	    - to: https://api.example.com
//	  onFallback:
//	    steps:
//	      - setBody:
//	          constant: "fallback"
func stepCircuitBreaker(l *loader, b *gocamel.RouteBuilder, n *yaml.Node, stepID string) (*StepNode, error) {
	m, err := asMapping(n, "circuitBreaker", "failureThreshold", "successThreshold", "openTimeout", "steps", "onFallback")
	if err != nil {
		return nil, err
	}

	attrs := map[string]string{}

	failThreshold, hasFail, failUnres, err := l.intOpt(m, "failureThreshold")
	if err != nil {
		return nil, err
	}
	if hasFail {
		if !failUnres && failThreshold <= 0 {
			return nil, nodeError(m.get("failureThreshold"), "circuitBreaker failureThreshold must be positive, got %d", failThreshold)
		}
		if failUnres {
			raw, _ := scalar(m.get("failureThreshold"), "failureThreshold")
			attrs["failureThreshold"] = raw
		} else {
			attrs["failureThreshold"] = strconv.FormatInt(failThreshold, 10)
		}
	}

	succThreshold, hasSucc, succUnres, err := l.intOpt(m, "successThreshold")
	if err != nil {
		return nil, err
	}
	if hasSucc {
		if !succUnres && succThreshold <= 0 {
			return nil, nodeError(m.get("successThreshold"), "circuitBreaker successThreshold must be positive, got %d", succThreshold)
		}
		if succUnres {
			raw, _ := scalar(m.get("successThreshold"), "successThreshold")
			attrs["successThreshold"] = raw
		} else {
			attrs["successThreshold"] = strconv.FormatInt(succThreshold, 10)
		}
	}

	openTimeout, rawTimeout, hasTimeout, timeoutUnres, err := l.durationOpt(m, "openTimeout")
	if err != nil {
		return nil, err
	}
	if hasTimeout {
		if !timeoutUnres && openTimeout <= 0 {
			return nil, nodeError(m.get("openTimeout"), "circuitBreaker openTimeout must be positive, got %s", openTimeout)
		}
		if timeoutUnres {
			attrs["openTimeout"] = rawTimeout
		} else {
			attrs["openTimeout"] = openTimeout.String()
		}
	}

	stepsNode := resolve(m.get("steps"))
	if stepsNode == nil || (stepsNode.Kind == yaml.ScalarNode && stepsNode.Tag == "!!null") ||
		(stepsNode.Kind == yaml.SequenceNode && len(stepsNode.Content) == 0) {
		return nil, nodeError(n, "circuitBreaker requires at least one step under \"steps\"")
	}

	var cb *gocamel.CircuitBreaker
	var mainContainer gocamel.ProcessorContainer
	if b != nil {
		cb = gocamel.NewCircuitBreaker()
		if hasFail && !failUnres {
			cb.SetFailureThreshold(int(failThreshold))
		}
		if hasSucc && !succUnres {
			cb.SetSuccessThreshold(int(succThreshold))
		}
		if hasTimeout && !timeoutUnres {
			cb.SetOpenTimeout(openTimeout)
		}
		mainPipe := gocamel.NewPipeline()
		cb.SetProcessor(mainPipe)
		b.Process(cb)
		mainContainer = mainPipe
	}

	tryID := stepID + "/try"
	mainChildren, err := l.within(b, mainContainer, m.get("steps"), "circuitBreaker", tryID)
	if err != nil {
		return nil, err
	}

	branches := []*BranchNode{
		{
			ID:     tryID,
			Kind:   "try",
			Label:  "circuitBreaker",
			Steps:  mainChildren,
			Line:   m.node.Line,
			Column: m.node.Column,
		},
	}

	if fbNode := m.get("onFallback"); fbNode != nil {
		fbMap, err := stepMapping(fbNode, "onFallback", "steps")
		if err != nil {
			return nil, err
		}
		var fbContainer gocamel.ProcessorContainer
		if cb != nil {
			fbPipe := gocamel.NewPipeline()
			cb.SetFallbackProcessor(fbPipe)
			fbContainer = fbPipe
		}
		fbID := stepID + "/onFallback"
		fbChildren, err := l.within(b, fbContainer, fbMap.get("steps"), "onFallback", fbID)
		if err != nil {
			return nil, err
		}
		line, col := nodePos(fbNode)
		branches = append(branches, &BranchNode{
			ID:     fbID,
			Kind:   "onFallback",
			Label:  "onFallback",
			Steps:  fbChildren,
			Line:   line,
			Column: col,
		})
	}

	if len(attrs) == 0 {
		attrs = nil
	}

	return &StepNode{
		ID:         stepID,
		Kind:       "circuitBreaker",
		Label:      "circuitBreaker",
		Attributes: attrs,
		Branches:   branches,
		Line:       m.node.Line,
		Column:     m.node.Column,
	}, nil
}

// stepClaimCheck maps the Claim Check EIP:
//
//	claimCheck:
//	  operation: Push | Pop | Get | Discard
//	  key: "order-${header.id}"    # optional
//	  repository: myClaimRepo      # optional; defaults to shared in-memory repository
func stepClaimCheck(l *loader, b *gocamel.RouteBuilder, n *yaml.Node, stepID string) (*StepNode, error) {
	m, err := asMapping(n, "claimCheck", "operation", "key", "repository")
	if err != nil {
		return nil, err
	}

	resolvedOp, rawOp, opUnres, err := l.requiredStrOpt(m, "operation", "claimCheck", false)
	if err != nil {
		return nil, err
	}

	var op gocamel.ClaimCheckOperation
	opDisplay := rawOp
	if !opUnres {
		switch strings.ToLower(strings.TrimSpace(resolvedOp)) {
		case "push":
			op = gocamel.ClaimCheckPush
		case "pop":
			op = gocamel.ClaimCheckPop
		case "get":
			op = gocamel.ClaimCheckGet
		case "discard":
			op = gocamel.ClaimCheckDiscard
		default:
			return nil, nodeError(m.get("operation"), "claimCheck operation must be Push, Pop, Get, or Discard, got %q", resolvedOp)
		}
		opDisplay = string(op)
	}

	resolvedKey, rawKey, hasKey, keyUnres, err := l.strOpt(m, "key", false)
	if err != nil {
		return nil, err
	}

	var repo gocamel.ClaimCheckRepository
	var repoName string
	if rn := m.get("repository"); rn != nil {
		if repo, repoName, err = lookupBean[gocamel.ClaimCheckRepository](l, rn, "claimCheckRepository"); err != nil {
			return nil, err
		}
	} else {
		if l.defaultClaimCheckRepo == nil {
			l.defaultClaimCheckRepo = gocamel.NewMemoryClaimCheckRepository()
		}
		repo = l.defaultClaimCheckRepo
	}

	if b != nil && !opUnres && !keyUnres {
		b.ClaimCheck(op, resolvedKey, repo)
	}

	attrs := map[string]string{"operation": opDisplay}
	if hasKey {
		attrs["key"] = rawKey
	}
	if repoName != "" {
		attrs["repository"] = repoName
	}

	label := "claimCheck " + opDisplay
	if hasKey {
		label += " " + truncateSnippet(rawKey, 32)
	}

	return &StepNode{
		ID:         stepID,
		Kind:       "claimCheck",
		Label:      label,
		Ref:        repoName,
		Attributes: attrs,
		Line:       m.node.Line,
		Column:     m.node.Column,
	}, nil
}

// stepLoadBalance maps the Load Balancer EIP:
//
//	loadBalance:
//	  roundRobin: {}               # or random: {}, custom: myBean, or strategy: roundRobin|random|<bean>
//	  steps:
//	    - to: direct:a
//	    - to: direct:b
func stepLoadBalance(l *loader, b *gocamel.RouteBuilder, n *yaml.Node, stepID string) (*StepNode, error) {
	m, err := asMapping(n, "loadBalance", "roundRobin", "random", "custom", "strategy", "steps")
	if err != nil {
		return nil, err
	}

	var stratKeys []string
	for _, k := range []string{"roundRobin", "random", "custom", "strategy"} {
		if m.has(k) {
			stratKeys = append(stratKeys, k)
		}
	}
	if len(stratKeys) > 1 {
		return nil, nodeError(n, "loadBalance declares several strategies (%s): keep only one", strings.Join(stratKeys, ", "))
	}

	var strategy gocamel.LoadBalancerStrategy = &gocamel.RoundRobinStrategy{}
	stratName := "roundRobin"
	stratRef := ""

	if len(stratKeys) == 1 {
		switch stratKeys[0] {
		case "roundRobin":
			if _, err := stepMapping(m.get("roundRobin"), "loadBalance roundRobin"); err != nil {
				return nil, err
			}
			strategy = &gocamel.RoundRobinStrategy{}
			stratName = "roundRobin"
		case "random":
			if _, err := stepMapping(m.get("random"), "loadBalance random"); err != nil {
				return nil, err
			}
			strategy = &gocamel.RandomStrategy{}
			stratName = "random"
		case "custom":
			var custom gocamel.LoadBalancerStrategy
			custom, stratRef, err = lookupBean[gocamel.LoadBalancerStrategy](l, m.get("custom"), "loadBalancerStrategy")
			if err != nil {
				return nil, err
			}
			strategy = custom
			stratName = stratRef
		case "strategy":
			sn := m.get("strategy")
			resolved, raw, unres, err := l.requiredStrOpt(m, "strategy", "loadBalance", false)
			if err != nil {
				return nil, err
			}
			if unres {
				stratName = raw
			} else {
				switch resolved {
				case "roundRobin":
					strategy = &gocamel.RoundRobinStrategy{}
					stratName = "roundRobin"
				case "random":
					strategy = &gocamel.RandomStrategy{}
					stratName = "random"
				default:
					var custom gocamel.LoadBalancerStrategy
					custom, stratRef, err = lookupBean[gocamel.LoadBalancerStrategy](l, sn, "loadBalancerStrategy")
					if err != nil {
						return nil, err
					}
					strategy = custom
					stratName = stratRef
				}
			}
		}
	}

	stepsNode := resolve(m.get("steps"))
	if stepsNode == nil || (stepsNode.Kind == yaml.ScalarNode && stepsNode.Tag == "!!null") ||
		(stepsNode.Kind == yaml.SequenceNode && len(stepsNode.Content) == 0) {
		return nil, nodeError(n, "loadBalance requires at least one step under \"steps\"")
	}

	var container gocamel.ProcessorContainer
	if b != nil {
		lb := gocamel.NewLoadBalancerProcessor(strategy)
		b.Process(lb)
		container = lb
	}

	children, err := l.within(b, container, m.get("steps"), "loadBalance", stepID)
	if err != nil {
		return nil, err
	}

	return &StepNode{
		ID:         stepID,
		Kind:       "loadBalance",
		Label:      "loadBalance " + stratName,
		Ref:        stratRef,
		Attributes: map[string]string{"strategy": stratName},
		Steps:      children,
		Line:       m.node.Line,
		Column:     m.node.Column,
	}, nil
}

// stepResequence maps the Resequencer EIP (stream mode):
//
//	resequence:
//	  simple: "${header.seq}"
//	  startSequence: 1
//	  timeout: 1s
//	  capacity: 1000
//	  steps:
//	    - to: mock:ordered
func stepResequence(l *loader, b *gocamel.RouteBuilder, n *yaml.Node, stepID string) (*StepNode, error) {
	allowed := append([]string{"startSequence", "timeout", "capacity", "steps"}, expressionKeys...)
	m, err := asMapping(n, "resequence", allowed...)
	if err != nil {
		return nil, err
	}

	e, err := requiredExpression(m, "resequence")
	if err != nil {
		return nil, err
	}
	if !e.isSimple() {
		return nil, nodeError(e.node, "resequence only supports the simple language")
	}
	_, tmpl, err := l.resolveSimpleText(e, "resequence")
	if err != nil {
		return nil, err
	}

	attrs := map[string]string{}

	startSeq, hasStart, startUnres, err := l.intOpt(m, "startSequence")
	if err != nil {
		return nil, err
	}
	if hasStart {
		if startUnres {
			raw, _ := scalar(m.get("startSequence"), "startSequence")
			attrs["startSequence"] = raw
		} else {
			attrs["startSequence"] = strconv.FormatInt(startSeq, 10)
		}
	}

	timeout := time.Second
	timeoutUnres := false
	if d, rawD, ok, unres, err := l.durationOpt(m, "timeout"); err != nil {
		return nil, err
	} else if ok {
		if !unres && d <= 0 {
			return nil, nodeError(m.get("timeout"), "resequence timeout must be positive, got %s", d)
		}
		timeoutUnres = unres
		if unres {
			attrs["timeout"] = rawD
		} else {
			timeout = d
			attrs["timeout"] = d.String()
		}
	}

	capacity, hasCap, capUnres, err := l.intOpt(m, "capacity")
	if err != nil {
		return nil, err
	}
	if hasCap {
		if !capUnres && capacity < 0 {
			return nil, nodeError(m.get("capacity"), "resequence capacity must not be negative, got %d", capacity)
		}
		if capUnres {
			raw, _ := scalar(m.get("capacity"), "capacity")
			attrs["capacity"] = raw
		} else {
			attrs["capacity"] = strconv.FormatInt(capacity, 10)
		}
	}

	var container gocamel.ProcessorContainer
	if b != nil && !startUnres && !timeoutUnres && !capUnres {
		exprFn := func(ex *gocamel.Exchange) (int64, error) {
			if val, ok := tmpl.EvaluateAsInt(ex); ok {
				return int64(val), nil
			}
			s, evalErr := tmpl.EvaluateAsString(ex)
			if evalErr != nil {
				return 0, evalErr
			}
			i, parseErr := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
			if parseErr != nil {
				return 0, fmt.Errorf("resequencer: failed to parse sequence as int: %s", s)
			}
			return i, nil
		}
		r := gocamel.NewResequencer(exprFn, startSeq, timeout)
		if hasCap {
			r.SetCapacity(int(capacity))
		}
		pipe := gocamel.NewPipeline()
		r.SetProcessor(pipe)
		b.Process(r)
		container = pipe
	}

	children, err := l.within(b, container, m.get("steps"), "resequence", stepID)
	if err != nil {
		return nil, err
	}

	if len(attrs) == 0 {
		attrs = nil
	}

	return &StepNode{
		ID:         stepID,
		Kind:       "resequence",
		Label:      "resequence " + truncateSnippet(e.text, 36),
		Expression: exprNode(e),
		Attributes: attrs,
		Steps:      children,
		Line:       m.node.Line,
		Column:     m.node.Column,
	}, nil
}

// stepSaga maps the Saga EIP:
//
//	saga:
//	  timeout: 5s
//	  recoverIncomplete: false
//	  repository: mySagaRepo
//	  actions:
//	    - action: direct:reserve
//	      compensation: direct:release
func stepSaga(l *loader, b *gocamel.RouteBuilder, n *yaml.Node, stepID string) (*StepNode, error) {
	m, err := asMapping(n, "saga", "timeout", "recoverIncomplete", "repository", "actions")
	if err != nil {
		return nil, err
	}

	attrs := map[string]string{}

	timeout, rawTimeout, hasTimeout, timeoutUnres, err := l.durationOpt(m, "timeout")
	if err != nil {
		return nil, err
	}
	if hasTimeout {
		if timeoutUnres {
			attrs["timeout"] = rawTimeout
		} else {
			attrs["timeout"] = timeout.String()
		}
	}

	recoverInc, recoverUnres, err := l.boolOpt(m, "recoverIncomplete")
	if err != nil {
		return nil, err
	}
	if m.has("recoverIncomplete") && !recoverUnres {
		attrs["recoverIncomplete"] = strconv.FormatBool(recoverInc)
	}

	var repo gocamel.SagaRepository
	var repoName string
	if rn := m.get("repository"); rn != nil {
		if repo, repoName, err = lookupBean[gocamel.SagaRepository](l, rn, "sagaRepository"); err != nil {
			return nil, err
		}
		if repoName != "" {
			attrs["repository"] = repoName
		}
	}

	actionsNode := resolve(m.get("actions"))
	if actionsNode == nil || actionsNode.Kind != yaml.SequenceNode || len(actionsNode.Content) == 0 {
		return nil, nodeError(n, "saga requires at least one entry under \"actions\"")
	}

	var sd *gocamel.SagaDefinition
	if b != nil {
		sd = b.Saga()
		if hasTimeout && !timeoutUnres {
			sd.Timeout(timeout)
		}
		if m.has("recoverIncomplete") && !recoverUnres {
			sd.RecoverIncomplete(recoverInc)
		}
		if repo != nil {
			sd.Repository(repo)
		}
	}

	branches := make([]*BranchNode, 0, len(actionsNode.Content))
	for i, item := range actionsNode.Content {
		am, err := asMapping(item, "saga action", "action", "compensation")
		if err != nil {
			return nil, err
		}
		actionNode := am.get("action")
		if actionNode == nil {
			return nil, nodeError(item, "saga action requires an \"action\" URI")
		}
		rawAction, err := scalar(actionNode, "action")
		if err != nil {
			return nil, err
		}
		if rawAction == "" {
			return nil, nodeError(actionNode, "saga action URI must not be empty")
		}
		resAction, dispAction, actUnres, err := l.resolveURIText(actionNode, rawAction)
		if err != nil {
			return nil, err
		}
		actScheme, err := l.validateEndpoint(actionNode, resAction, dispAction, actUnres, false)
		if err != nil {
			return nil, err
		}

		var resComp, dispComp, compScheme string
		var compLine, compCol int
		if compNode := am.get("compensation"); compNode != nil {
			rawComp, err := scalar(compNode, "compensation")
			if err != nil {
				return nil, err
			}
			if rawComp != "" {
				var compUnres bool
				resComp, dispComp, compUnres, err = l.resolveURIText(compNode, rawComp)
				if err != nil {
					return nil, err
				}
				compScheme, err = l.validateEndpoint(compNode, resComp, dispComp, compUnres, false)
				if err != nil {
					return nil, err
				}
				compLine, compCol = nodePos(compNode)
			}
		}

		if sd != nil {
			sd.Action(resAction, resComp)
		}

		actLine, actCol := nodePos(actionNode)
		actionStep := &StepNode{
			ID:     fmt.Sprintf("%s/action-%d", stepID, i),
			Kind:   "to",
			Label:  "action " + dispAction,
			URI:    dispAction,
			Scheme: actScheme,
			Line:   actLine,
			Column: actCol,
		}
		branchSteps := []*StepNode{actionStep}
		if dispComp != "" {
			branchSteps = append(branchSteps, &StepNode{
				ID:     fmt.Sprintf("%s/compensation-%d", stepID, i),
				Kind:   "compensation",
				Label:  "compensate " + dispComp,
				URI:    dispComp,
				Scheme: compScheme,
				Line:   compLine,
				Column: compCol,
			})
		}
		branches = append(branches, &BranchNode{
			ID:     fmt.Sprintf("%s/step-%d", stepID, i),
			Kind:   "sagaAction",
			Label:  dispAction,
			Steps:  branchSteps,
			Line:   am.node.Line,
			Column: am.node.Column,
		})
	}
	if sd != nil {
		sd.End()
	}

	if len(attrs) == 0 {
		attrs = nil
	}

	return &StepNode{
		ID:         stepID,
		Kind:       "saga",
		Label:      fmt.Sprintf("saga (%d action(s))", len(branches)),
		Ref:        repoName,
		Attributes: attrs,
		Branches:   branches,
		Line:       m.node.Line,
		Column:     m.node.Column,
	}, nil
}
