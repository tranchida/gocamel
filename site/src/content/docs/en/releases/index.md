---
title: "Release Notes"
sidebar:
  order: 0
---

Version history and upgrade notes for GoCamel. Latest release: **v1.4.0** (Go 1.27+).

| Version | Summary |
| :--- | :--- |
| [**v1.4.0**](./v1.4.0/) | Version **v1.4.0**, dated December 29, 2026, is a feature release with no breaking change. It completes Enterprise Integration Pattern coverage in the YAML Route DSL (`aggregate`,… |
| [**v1.3.0**](./v1.3.0/) | Version **v1.3.0**, dated December 28, 2026, is a feature release with no breaking change. It brings full NATS JetStream support (durable Pull consumers, explicit/automatic… |
| [**v1.2.0**](./v1.2.0/) | Version **v1.2.0**, dated December 23, 2026, is a correctness release that follows a full code review. It fixes messages lost without an error, payloads altered on the way, and a few… |
| [**v1.1.0**](./v1.1.0/) | Version **v1.1.0**, dated December 20, 2026, is a feature release with no breaking change. It brings stdlib-only XML processing (XPath 1.0 and XML Schema validation) to the core, a… |
| [**v1.0.0**](./v1.0.0/) | Version **v1.0.0**, dated November 23, 2026, is the first stable release of GoCamel. It follows a comprehensive security, concurrency, and correctness audit covering the core routing… |
| [**v0.20.0**](./v0.20.0/) | Version **v0.20.0**, dated November 16, 2026, follows a code review of the core routing engine and the `file` component. Several HTTP routes can now share one port, nine findings are… |
| [**v0.19.1**](./v0.19.1/) | Version **v0.19.1**, dated November 9, 2026, is a patch release for the consumer lifecycle, shutdown and queue-draining hardening introduced in v0.19.0. Every component and observability… |
| [**v0.19.0**](./v0.19.0/) | Version **v0.19.0**, dated October 31, 2026, delivers a comprehensive concurrency, goroutine lifecycle, and shutdown resilience overhaul across the core routing engine, optional… |
| [**v0.18.0**](./v0.18.0/) | Version **v0.18.0**, dated October 16, 2026, introduces the TypeSafe Jev decision component and comprehensive security, concurrency, and reliability remediations across the core routing… |
| [**v0.17.0**](./v0.17.0/) | Version **v0.17.0**, dated October 11, 2026, moves the repository from GitLab to GitHub and changes the Go module path. It contains one breaking change for importers: the module path.… |
| [**v0.16.0**](./v0.16.0/) | Version **v0.16.0**, dated October 5, 2026, is a feature release: the `mock` component and route advice for testing routes, `OnException` per-error-type handlers, and a persistent Saga… |
| [**v0.15.0**](./v0.15.0/) | Version **v0.15.0**, dated October 5, 2026, is a security and resilience release with the fixes from a dual-model code review. It contains one breaking change: the Anthropic and Ollama… |
| [**v0.14.2**](./v0.14.2/) | Version **v0.14.2**, dated October 3, 2026, fixes the module tags of v0.14.0 and v0.14.1. The core code is the same as v0.14.0: read the [v0.14.0 release notes](../v0.14.0/) for the… |
| [**v0.14.0**](./v0.14.0/) | Version **v0.14.0**, dated October 3, 2026, is a security and reliability release with the fixes from the 2026-09 and 2026-10 security and code reviews. Some defaults changed: read… |
| [**v0.13.1**](./v0.13.1/) | Version **v0.13.1**, dated September 12, 2026, is a security patch for the ZIP and tar.gz data formats. |
| [**v0.13.0**](./v0.13.0/) | Version **v0.13.0**, dated September 5, 2026, adds archive data formats with password support and the new STOMP/ActiveMQ component. |
| [**v0.12.2**](./v0.12.2/) | Version **v0.12.2** is a patch release for the Go 1.27 toolchain and lint configuration. |
| [**v0.12.0**](./v0.12.0/) | Version **v0.12.0**, dated September 5, 2026, fixes 18 findings affecting routing, delivery, concurrency and component lifecycle. It adds 23 regression tests. |
