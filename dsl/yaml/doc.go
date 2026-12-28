// Package yamldsl loads GoCamel routes from YAML files, in a syntax modelled
// on the Apache Camel YAML DSL. Every YAML step is mapped onto the fluent
// RouteBuilder DSL, so a YAML route behaves exactly like its Go equivalent.
//
//	# routes.yaml
//	- route:
//	    id: orders
//	    from:
//	      uri: direct:orders
//	      steps:
//	        - setHeader:
//	            name: received
//	            simple: "${date:now:2006-01-02}"
//	        - choice:
//	            when:
//	              - simple: "${body contains 'urgent'}"
//	                steps:
//	                  - to: direct:urgent
//	            otherwise:
//	              steps:
//	                - log: "standard order: ${body}"
//
// Load the file before starting the context:
//
//	ctx := gocamel.NewCamelContext()
//	ctx.AddComponent("direct", gocamel.NewDirectComponent())
//	if _, err := yamldsl.LoadRoutesFromFile(ctx, "routes.yaml"); err != nil {
//	    log.Fatal(err)
//	}
//	_ = ctx.Start()
//
// Go-only objects (processors, aggregation strategies, idempotent
// repositories) are referenced by name from the CamelContext registry.
// Configuration placeholders ({{prop:key}}, {{prop:key:default}}) and secrets
// ({{secret:key}}) can be injected via WithPropertyResolver and
// WithSecretResolver without exposing resolved secrets in errors or exported
// graphs. Use ParseAndValidate or ParseGraph for dry-run validation and
// structured route graph export (RouteSpec.FlowGraph). SupportedSteps lists
// the available steps. Errors return *ParseError with the YAML line and column
// of the faulty element, and loading is all-or-nothing.
package yamldsl
