+++
title = "DSL YAML"
weight = 15
+++
## Vue d'Ensemble

Le module optionnel `github.com/tranchida/gocamel/dsl/yaml` (package `yamldsl`) charge des routes depuis des fichiers
YAML. Sa syntaxe est un sous-ensemble du [DSL YAML d'Apache Camel](https://camel.apache.org/components/next/others/yaml-dsl.html) :
les connaissances Camel existantes s'appliquent directement. Chaque step YAML est traduit en un appel du DSL fluide
`RouteBuilder` : une route YAML et son équivalent Go construisent les mêmes processeurs et se comportent de façon
identique.

Le module vit hors du core, qui reste sans dépendance tierce. Il dépend de `go.yaml.in/yaml/v3`.

```bash
go get github.com/tranchida/gocamel/dsl/yaml@latest
```

## Chargement des routes

```go
import (
	"github.com/tranchida/gocamel"
	yamldsl "github.com/tranchida/gocamel/dsl/yaml"
)

ctx := gocamel.NewCamelContext()
ctx.AddComponent("direct", gocamel.NewDirectComponent())
ctx.GetComponentRegistry().Bind("audit", myAuditProcessor) // beans référencés par nom

routes, err := yamldsl.LoadRoutesFromFile(ctx, "routes.yaml")
if err != nil {
	log.Fatal(err)
}
_ = routes
ctx.Start()
```

`LoadRoutes(ctx, io.Reader)` et `LoadRoutesFromBytes(ctx, []byte)` sont aussi disponibles.

- **Atomique** : si une route est invalide, aucune route du fichier n'est ajoutée au contexte.
- **Erreurs précises** : chaque erreur indique la ligne et la colonne YAML, par ex.
  `yaml dsl: line 8, column 23: to requires a non-empty "uri"`. Les steps et clés inconnus sont rejetés.
- **Plusieurs documents** : un fichier peut contenir plusieurs documents YAML séparés par `---`.
- **Configuration de confiance** : un fichier de routes peut utiliser n'importe quel composant enregistré (`exec`,
  `sql`, `file`, ...). Ne chargez jamais de routes depuis une source non fiable. La taille est limitée à
  `MaxDocumentSize` (16 Mio). Un alias qui désigne un nœud le contenant, ou des alias qui produisent plus d'un million
  de nœuds, sont rejetés.

## Structure d'une route

```yaml
- route:
    id: orders                 # ID de route, optionnel
    description: Order intake  # optionnel
    messageHistory: true       # optionnel, EnableMessageHistory()
    errorHandler:              # optionnel, DeadLetterChannel()
      deadLetterChannel:
        deadLetterUri: direct:dlq
        handled: true
        redeliveryPolicy:
          maximumRedeliveries: 3
          redeliveryDelay: 500   # ms, ou une durée Go comme 500ms
          backOffMultiplier: 2
    from:
      uri: timer:tick
      parameters:              # ajoutés à la query string de l'URI
        period: 5000
      steps:
        - to: direct:next

# Forme courte sans paramètres de route
- from:
    uri: direct:next
    steps:
      - log: "${body}"
```

## Expressions

Les steps qui prennent une expression acceptent les langages `simple` et `constant`, sous les trois formes Camel :

```yaml
- setBody:
    simple: "Hello ${header.name}"
- setBody:
    simple:
      expression: "Hello ${header.name}"
- setBody:
    expression:
      constant: "Hello"
```

Les durées sont soit en millisecondes (`500`, comme dans Camel), soit des durées Go (`500ms`, `2s`).

## Steps supportés

| Step | Équivalent fluide | Exemple |
|------|-------------------|---------|
| `to` / `toD` | `To` / `ToD` | `to: direct:a` ou `to: {uri: http://host, parameters: {timeout: 5s}}` |
| `wireTap` | `WireTap` | `wireTap: direct:audit` |
| `enrich` / `pollEnrich` | `Enrich` / `PollEnrich` | `enrich: {uri: direct:lookup, aggregationStrategy: merge}` |
| `setBody` / `transform` | `SimpleSetBody`, `SetBody` / `TransformSimple` | `setBody: {simple: "${body}"}` |
| `setHeader` / `setProperty` | `SimpleSetHeader`, `SetHeader` / `SetProperty(Func)` | `setHeader: {name: h, constant: v}` |
| `removeHeader(s)` / `removeProperty(ies)` | `RemoveHeader(s)` / `RemoveProperty(ies)` | `removeHeaders: {pattern: "tmp*", excludePattern: tmpKeep}` |
| `log` | `LogSimple` | `log: "Received ${body}"` |
| `process` | `ProcessRef` | `process: {ref: myProcessor}` |
| `stop` | `Stop` | `stop: {}` |
| `filter` | `Filter` / Choice | voir ci-dessous |
| `choice` | `Choice` | liste `when` + `otherwise` optionnel |
| `split` | `Split` / `SplitXPath` | `tokenize`, `xpath`, `simple`, `parallelProcessing`, `maxConcurrency`, `aggregationStrategy`. `simple: "${body}"` seul donne un exchange par élément d'une liste |
| `aggregate` | `Aggregate` | `correlationExpression`, `completionSize`, `completionTimeout`, `completionPredicate`, `aggregationStrategy` (défaut : `groupedBody`), `aggregationRepository` (défaut : mémoire), `steps` optionnels |
| `resequence` | `Resequence` | `simple`, `startSequence`, `timeout`, `capacity`, `steps` |
| `loop` | `Loop` / `LoopSimple` | `loop: {constant: 3, steps: [...]}` |
| `multicast` | `Multicast` | chaque step est une branche ; `parallelProcessing`, `aggregationStrategy` |
| `loadBalance` | `LoadBalance` | `roundRobin`, `random`, ou `custom` / `strategy` + `steps` |
| `pipeline` | `Pipeline` | regroupe des steps, par ex. une branche multicast à plusieurs étapes |
| `doTry` | `DoTry` | `doCatch` (avec `exception`) et `doFinally` |
| `circuitBreaker` | `CircuitBreaker` | `failureThreshold`, `successThreshold`, `openTimeout`, `steps`, `onFallback.steps` optionnel |
| `claimCheck` | `ClaimCheck` | `operation` (`Push`, `Pop`, `Get`, `Discard`), `key` et `repository` optionnels |
| `saga` | `Saga` | `timeout`, `recoverIncomplete`, `repository` optionnel, `actions` (`action` + `compensation` optionnelle) |
| `recipientList` / `routingSlip` / `dynamicRouter` | mêmes noms | `routingSlip: {simple: "${header.slip}"}` |
| `delay` | `Delay` / `DelayFunc` | `delay: 500` ou `delay: {simple: "${header.wait}"}` |
| `throttle` | `Throttle` | `throttle: {constant: 10, timePeriodMillis: 1000}` |
| `sample` | `Sample` / `SampleEvery` | `sample: {samplePeriod: 1000}` ou `{messageFrequency: 10}` |
| `validate` | `Validate` | `validate: {simple: "${body != ''}"}` |
| `idempotentConsumer` | `IdempotentConsumer` | `{simple: "${header.id}", idempotentRepository: repo}` |
| `marshal` / `unmarshal` | `MarshalJson`, `UnmarshalCSV`, ... | `json`, `xml`, `csv`, `zip`, `tarGz`, `rss` |

`yamldsl.SupportedSteps()` renvoie la liste à l'exécution.

### Filter

Avec des `steps` imbriqués, `filter` suit Apache Camel : seuls les steps imbriqués sont sautés pour les échanges qui
ne correspondent pas, et la route continue. Sans `steps`, il correspond au `Filter` fluide : les échanges non
conformes sont arrêtés.

```yaml
- filter:
    simple: "${header.type == 'order'}"
    steps:
      - to: direct:orders
- to: direct:all   # reçoit tous les échanges
```

### Choice, split et blocs imbriqués

Les blocs s'imbriquent librement :

```yaml
- split:
    tokenize: "\n"
    parallelProcessing: true
    steps:
      - choice:
          when:
            - simple: "${body startsWith 'ERR'}"
              steps:
                - to: direct:errors
          otherwise:
            steps:
              - to: direct:lines
```

### Do-Try-Catch

Les erreurs GoCamel n'ont pas de nom de classe : une entrée `exception` d'un `doCatch` correspond quand le message
d'erreur la contient. Un `doCatch` sans `exception` attrape toutes les erreurs.

```yaml
- doTry:
    steps:
      - to: http://inventory/api
    doCatch:
      - exception: [ "timeout", "connection refused" ]
        steps:
          - to: direct:retryLater
    doFinally:
      steps:
        - log: "inventory call done"
```

### Aggregate et stratégies intégrées

`aggregate` corrèle les échanges en mémoire (ou via un `aggregationRepository` persistant tel que `NATSKVAggregationRepository` ou `SQLAggregationRepository`) et reconnaît les noms intégrés d'`aggregationStrategy` (`groupedBody`, `groupedMessage`, `useLatest`, `useOriginal`, `stringConcat`) ainsi que tout bean enregistré dans le registre (prioritaire) :

```yaml
- route:
    id: correlate-scans
    onException:
      - exception: [ "timeout" ]
        maximumRedeliveries: 2
        redeliveryDelay: 250ms
        handled: true
        steps:
          - to: direct:errors
    from:
      uri: direct:scans
      steps:
        - aggregate:
            correlationExpression:
              simple: "${header.X-Scan-Key}"
            completionSize: 2
            completionTimeout: 5m
            aggregationStrategy: groupedMessage
            steps:
              - marshal:
                  json: {}
              - to: direct:combined
```

## Beans et objets Go

Les processeurs, stratégies personnalisées et dépôts persistants sont des valeurs Go. Enregistrez-les dans le registre
du contexte et référencez-les par leur nom :

| Clé | Type attendu | Résolution |
|-----|--------------|------------|
| `process.ref` | `gocamel.Processor` | à l'exécution (comme `ProcessRef`) |
| `aggregationStrategy` | `gocamel.AggregationStrategy` | au chargement (intégrés : `groupedBody`, `groupedMessage`, `useLatest`, `useOriginal`, `stringConcat`) |
| `aggregationRepository` | `gocamel.AggregationRepository` | au chargement (défaut : en mémoire) |
| `claimCheck.repository` | `gocamel.ClaimCheckRepository` | au chargement (défaut : mémoire partagé) |
| `loadBalance.custom` | `gocamel.LoadBalancerStrategy` | au chargement (intégrés : `roundRobin`, `random`) |
| `saga.repository` | `gocamel.SagaRepository` | au chargement (défaut : en mémoire) |
| `idempotentRepository` | `gocamel.IdempotentRepository` | au chargement (défaut : en mémoire) |

## Placeholders & secrets

Les routes peuvent référencer de la configuration externe et des secrets chiffrés via des placeholders typés :

- `{{prop:<clé>}}` et `{{prop:<clé>:<défaut>}}` — résolus via `PropertyResolver` (`WithPropertyResolver`).
- `{{secret:<clé>}}` — résolus via `SecretResolver` (`WithSecretResolver`). Les valeurs par défaut inline sont interdites sur les secrets.
- Les expressions de templates Go telles que `{{.Name}}` restent intactes.

```go
routes, err := yamldsl.LoadRoutesFromFile(ctx, "routes.yaml",
	yamldsl.WithPropertyResolver(yamldsl.MapPropertyResolver{"nats.url": "nats://127.0.0.1:4222"}),
	yamldsl.WithSecretResolver(monVaultResolver),
)
```

Les valeurs résolues de secrets sont masquées dans toutes les erreurs retournées, échappées selon leur position dans l'URI
(anti-injection de paramètres), jamais passées au parseur Simple Language (anti-injection `${...}`), et interdites dans
les steps `log` et les prédicats (`filter`, `choice.when`, `validate`).

## Validation à sec & export du graphe

Utilisez `ParseAndValidate([]byte, ...Option)`, `ParseGraph(io.Reader, ...Option)` ou `ParseGraphFromFile(path, ...Option)`
pour valider des routes YAML sans muter de `CamelContext` et obtenir un `*yamldsl.Graph` sérialisable en JSON :

```go
graph, err := yamldsl.ParseAndValidate(yamlBytes,
	yamldsl.WithValidationContext(ctx),            // optionnel : vérifie composants & beans enregistrés
	yamldsl.WithAllowedSchemes("nats-js", "http"), // optionnel : restreint les connecteurs autorisés
)
if err != nil {
	var pe *yamldsl.ParseError
	if errors.As(err, &pe) {
		fmt.Printf("erreur ligne %d:%d : %s\n", pe.Line, pe.Column, pe.Message)
	}
}
flow := graph.Routes[0].FlowGraph() // nœuds & arêtes à plat pour rendu SVG / Mermaid
```

Le `Graph` exporté recense `Properties`, `Secrets`, `EndpointSchemes` et `ReferencedBeans`. Les identifiants codés en
dur dans les URIs sont masqués et aucune valeur de secret résolue n'apparaît jamais dans le graphe.

## Non supporté

Les entrées de premier niveau `beans`, `routeConfiguration`, `routeTemplate`, `rest`, `intercept` et `onException`
(au niveau racine) sont rejetées avec une erreur explicite : déclarez `errorHandler` et `onException` dans chaque
`route:` ou configurez-les en Go. Les langages d'expression autres que `simple` et `constant` (hors `split.xpath`) ne
sont pas disponibles ; utilisez les fonctions Simple comme `${jsonpath:...}` ou `${xpath:...}`.

## Briques de base

Le module s'appuie sur `RouteBuilder.Within(container, func(*RouteBuilder))`, une méthode du core qui remplit
n'importe quel conteneur de processeurs (`Pipeline`, `Splitter`, `LoopProcessor`, `Multicast`, ...) avec tout le DSL
fluide, en partageant le cycle de vie de la route et l'accumulation d'erreurs. D'autres front-ends déclaratifs peuvent
l'utiliser de la même façon.
