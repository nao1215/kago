module github.com/nao1215/kago

go 1.26

require (
	github.com/fsnotify/fsnotify v1.9.0
	github.com/goccy/go-yaml v1.19.2
	github.com/jezek/xgb v1.1.1
	pgregory.net/rapid v1.2.0
)

require golang.org/x/sys v0.42.0 // indirect

tool github.com/nao1215/kago/cmd/internal/kagodev
