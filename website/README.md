# website/

The documentation website, https://nao1215.github.io/kago/, built with Hugo
and deployed by `.github/workflows/website.yml` on every push to `main` that
touches `website/`, `doc/`, `schema/`, the e2e specs below or `README.md`.
Pull requests that touch them build and check the site without deploying it.

The reference pages are generated at build time from files committed in the
repository. Hugo mounts them read-only (`hugo.toml`) and a shortcode per page
turns them into Markdown tables:

| Source | Shortcode | Page |
|--------|-----------|------|
| `schema/vocabulary.txt` | `vocabulary` | `/reference/` |
| `schema/diagnostics.json` | `diagnostics` | `/diagnostics/` |
| `schema/atago-alignment.txt` | `atago-alignment` | `/atago/` |
| `e2e/thirdparty/*.kago.yaml`, `e2e/rosier/*.kago.yaml` | `applications` | `/applications/` |
| `doc/img/` | | served as `/img/` |

`go tool kagodev generate` writes the three `schema/` files; the hygiene tests
fail when a committed copy drifts from the code. Do not copy their content
into a page by hand.

The landing, Install, Getting started and CI pages under `content/` are
written by hand.

```shell
make website        # test the checker, build into website/public, check the output (requires hugo)
make website-serve  # live-reload server for local editing
```

`make website` ends with `tools/check-site.py`, which fails when a key,
diagnostic, alignment entry or application scenario of the source files is
missing from the built pages.

There is no theme dependency: `layouts/` and `assets/css/` are the whole
design, shared with atago's site. `assets/css/chroma.css` is generated
(`hugo gen chromastyles`); regenerate it only when changing the highlight
style.
