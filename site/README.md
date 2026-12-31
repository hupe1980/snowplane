# Snowplane website

Use Zola 0.23.6, Go and just. Run the following recipes from the repository root.

| Command | Result |
| --- | --- |
| `just site-serve` | Generate the reference and preview with live reload |
| `just site-check` | Build production HTML and check links, headings, metadata and structured data |
| `just site-build` | Generate the reference and write `site/public/` |

Edit guides in `site/content/`. The homepage FAQ and its structured data share the entries in `site/content/_index.md`. Each guide has a title, a unique description, a navigation group and a weight. Link to other pages with Zola's `@/page.md` syntax. Keep examples consistent with `config/samples/` and use `get_url` for local assets.

The generator owns `site/content/reference/*.md` except `_index.md`. Update Go API comments and regenerate CRDs before rebuilding those pages. Keep the published URL prefix when testing GitHub Pages builds.

## Publishing

The website workflow validates pull requests. A push or manual workflow run on main builds with a pinned Zola binary and deploys only the rendered HTML and assets to GitHub Pages. Set the repository's Pages source to GitHub Actions. The production URL is configured in `site/zola.toml`.
