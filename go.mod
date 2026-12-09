module github.com/nao1215/kago

go 1.26.9

require (
	github.com/ebitengine/purego v0.11.3
	github.com/fsnotify/fsnotify v1.10.1
	github.com/goccy/go-yaml v1.19.2
	github.com/jezek/xgb v1.3.1
	github.com/mattn/go-shellwords v1.0.17
	github.com/santhosh-tekuri/jsonschema/v6 v6.0.3
	golang.org/x/sys v0.50.0
	pgregory.net/rapid v1.3.0
)

require golang.org/x/text v0.44.0 // indirect

tool github.com/nao1215/kago/cmd/internal/kagodev
