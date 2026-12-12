# OwlCNI documentation

The published documentation is a landing page plus one book per reader. The sources are in
`docs/guide/`.

| What | Where | For |
|---|---|---|
| Landing page | [docs/guide/index.html](guide/index.html) | The front door: one card per book |
| User guide | [docs/guide/user/](guide/user/README.md) | Everyone |
| Logo | [docs/guide/logo.svg](guide/logo.svg) | The owl mark; also the site's icon |
| Architecture diagram | [spec](guide/user/images/architecture.yaml), [picture](guide/user/images/architecture.svg), [theme](guide/svg-theme/owl/theme.toml) | Drawn from the spec with `make docs-diagrams` |
| Lab guides | [lab/guides/](../lab/guides/README.md) | Hands-on learners; not part of the published site |
| Design notes | [docs/design/](design/README.md) | People who change the code; not part of the published site |

There is no operator book: OwlCNI is a teaching tool that runs only in the lab, so
`docs/guide/.docs-template.json` marks that book as optional.

## Build and preview

| Command | What it does |
|---|---|
| `make docs` | Check the books, then build all of them into `site/` |
| `make docs-check` | Check the links and the structure of the books |
| `make docs-diagrams` | Draw the diagrams again from their specs (needs the `svggod` command) |
| `make docs-serve BOOK=user` | Preview one book with live reload |
| `make docs-site` | Build everything and serve the whole site from the landing page |

The books are GitBook-compatible Markdown and are built with [mdBook](https://github.com/rust-lang/mdBook).
A page is published only when its book's `SUMMARY.md` lists it.
