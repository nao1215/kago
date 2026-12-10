---
title: "Diagnostics"
description: "Every KGO diagnostic code kago reports, what it means and how to fix it."
toc: true
filter: true
---

Generated at build time from [`schema/diagnostics.json`](https://github.com/nao1215/kago/blob/main/schema/diagnostics.json), which `go tool kagodev generate` writes from the registry in `internal/diag`. `kago explain CODE` prints the same text. Since is the kago release that introduced the code; unreleased means merged to main but not yet released.

{{% diagnostics %}}
