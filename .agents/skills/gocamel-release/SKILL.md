---
name: gocamel-release
description: >-
  Prepare a GoCamel release: check preconditions, update CHANGELOG.md, bump
  version references in bilingual READMEs and Starlight docs, bump module
  dependencies across components/*, observability/*, and examples, and run the
  full workspace check. Use only when the user explicitly asks to prepare a
  release.
---

# GoCamel Release Preparation

Prepare a release for the version requested by the user (e.g. `v1.3.0`). Model it on previous release commits (e.g. `git log --grep="chore(release)" -n 3 --oneline`).

> Do **not** create Git tags or push unless the user explicitly asks.

## Steps

1. **Preconditions**
   - Verify the working tree is clean (`git status`) and branch is `main`.
   - Confirm `./check.sh --lint` passes.

2. **Changelog**
   - Collect commits since the last tag:
     ```bash
     git log "$(git describe --tags --abbrev=0)"..HEAD --oneline
     ```
   - Add a dated `<version>` section to `CHANGELOG.md`, grouped by Conventional Commit type, matching the existing style.

3. **Bilingual Docs**
   - Search for the previous version string and update version references in:
     - `README.md` and `README.fr.md`
     - `site/src/content/docs/en/` and `site/src/content/docs/fr/` (including `releases/index.md`)
     - `site/src/components/SiteTitle.astro` and `site/src/components/LandingPage.astro`

4. **Module Dependencies**
   - In every `components/*`, `observability/*`, and `examples` module, bump the `github.com/tranchida/gocamel` requirement to `<version>` in `go.mod`.
   - Keep the `go.work` workspace in effect (the new tag does not exist yet).
   - Never edit `go.sum` by hand; update it via the toolchain (`go mod tidy`) only once the tag is published.

5. **Verify**
   - Run `./check.sh` and report any failing module.

6. **Commit**
   - Propose `chore(release): prepare <version>` and ask before committing.
   - Leave tagging and pushing to the user.
