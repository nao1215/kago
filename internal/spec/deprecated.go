package spec

// deprecatedKeys names, by scope, the keys v0.2.0 renamed or replaced and
// what to write instead. A spec that still uses one is rejected with that
// message rather than with an unknown key.
var deprecatedKeys = map[string]map[string]string{
	"App":       {"ready": "app.ready is app.idle since v0.2.0: it gates the first step, every input and every shot"},
	"Step":      {"measure": "measure is record since v0.2.0: write record: NAME to measure through the input's settling, or record: {name: NAME, until: CONDITION}"},
	"RSSGrowth": {"measure": "rss_growth.measure is rss_growth.record since v0.2.0", "at_most": "rss_growth.at_most is rss_growth.lte since v0.2.0"},
}
