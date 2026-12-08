package spec

import (
	"maps"
)

// Word declares one spelling, type and meaning across all of its allowed scopes.
type Word struct {
	// Key is the only accepted YAML spelling.
	Key string
	// Bindings maps object names to implementation fields.
	Bindings map[string]string
	// Kind names the value contract in the kind table.
	Kind string
	// Meaning describes the same behavior in every scope.
	Meaning string
	// Required lists scopes in which the key must occur.
	Required []string
	// Choice lists scopes in which the key is one of mutually exclusive actions or conditions.
	Choice []string
	// Qualifies maps a scope to the choice key this key may accompany there;
	// beside it the key qualifies that condition instead of selecting its own.
	Qualifies map[string]string
	// Expands reports that ${name} references in the value expand when the
	// scenario runs; parsing rejects a name no scenario can define.
	Expands bool
}

var step, wait = []string{"Step"}, []string{"Wait"}

var vocabulary = []Word{
	{"version", map[string]string{"Spec": "Version"}, "version", "Schema version, currently 1.", []string{"Spec"}, nil, nil, false},
	{"suite", map[string]string{"Spec": "Suite"}, "Suite", "Suite report label.", nil, nil, nil, false},
	{"app", map[string]string{"Spec": "App", "Scenario": "App"}, "App", "Application launch configuration. A scenario's app overrides the suite's key by key; a written list, map or object replaces the suite's whole value. command and size are required once merged.", nil, nil, nil, false},
	{"settling", map[string]string{"Spec": "Settling", "Scenario": "Settling"}, "Settling", "Automatic visual settling after launch and input. A scenario's settling overrides the suite's key by key.", nil, nil, nil, false},
	{"threshold", map[string]string{"Spec": "Threshold", "Shot": "Threshold"}, "Threshold", "Allowed channel delta and changed-pixel percentage.", nil, nil, nil, false},
	{"scenarios", map[string]string{"Spec": "Scenarios"}, "Scenario[]", "Isolated scenarios to execute.", []string{"Spec"}, nil, nil, false},
	{"name", map[string]string{"Suite": "Name", "Scenario": "Name", "Shot": "Name"}, "identifier", "Filesystem-safe identifier that labels the object.", []string{"Scenario", "Shot", "Suite"}, nil, nil, false},
	{"command", map[string]string{"App": "Command"}, "string", "Program to launch: split into words with shell quoting and executed directly, unless shell is true.", nil, nil, nil, true},
	{"shell", map[string]string{"App": "Shell"}, "boolean", "Runs command through /bin/sh -c, for pipes, redirects and shell expansion.", nil, nil, nil, false},
	{"env", map[string]string{"App": "Env"}, "strings", "Application environment overrides. Unless set here, HOME is ${workdir}/home and XDG_CONFIG_HOME, XDG_DATA_HOME, XDG_CACHE_HOME and XDG_STATE_HOME are home/.config, home/.local/share, home/.cache and home/.local/state under it, created empty before the fixtures; DBUS_SESSION_BUS_ADDRESS is not inherited.", nil, nil, nil, true},
	{"cwd", map[string]string{"App": "Cwd"}, "dir", "Application working directory: an absolute directory, or a directory inside the scenario workdir.", nil, nil, nil, true},
	{"window_title", map[string]string{"App": "WindowTitle"}, "regexp", "Go regular expression filtering eligible initial or replacement subject titles. Omission accepts any title; focus changes never replace a live subject.", nil, nil, nil, false},
	{"size", map[string]string{"App": "Size"}, "size", "Logical client width and height.", nil, nil, nil, false},
	{"ready", map[string]string{"App": "Ready"}, "Ready", "Readiness probe on a file: the steps start once the file exists and is non-empty, or equals the given text; every input waits for it to hold, at once when it has held for stable_for since its last write, and every shot waits for it to hold again.", nil, nil, nil, false},
	{"quit", map[string]string{"App": "Quit"}, "Quit", "Clean exit protocol: when the scenario ends kago creates the file and waits up to timeout for the application to exit. Without it kago asks the application to close its windows and waits one second, then sends SIGTERM, then SIGKILL after one second.", nil, nil, nil, false},
	{"fixtures", map[string]string{"App": "Fixtures"}, "Fixture[]", "Files written into the scenario workdir before launch, each from inline content or copied from a file beside the spec.", nil, nil, nil, false},
	{"path", map[string]string{"Fixture": "Path"}, "workdir_file", "The file to create in the scenario workdir.", []string{"Fixture"}, nil, nil, true},
	{"content", map[string]string{"Fixture": "Content"}, "string", "Inline text content of the file.", nil, nil, nil, true},
	{"from", map[string]string{"Fixture": "From"}, "spec_file", "Copies an existing file, resolved relative to the spec file's directory unless absolute.", nil, nil, nil, true},
	{"file", map[string]string{"Ready": "File", "Quit": "File", "Wait": "File"}, "workdir_file", "File in the scenario workdir. app.ready and a file wait read it and hold once it exists and is non-empty, or equals the given text; app.quit creates it to ask the application to quit.", []string{"Ready", "Quit"}, wait, nil, true},
	{"equals", map[string]string{"Ready": "Equals", "Wait": "Equals"}, "string", "Text the file must equal, with CRLF read as LF and one trailing newline ignored on both sides; an empty value requires an empty file, and without equals any non-empty content holds.", nil, nil, nil, true},
	{"timeout", map[string]string{"App": "Timeout", "Ready": "Timeout", "Quit": "Timeout", "Settling": "Timeout", "Wait": "Timeout"}, "duration", "Maximum time allowed for the condition, the application's exit, or each driver operation; does not limit the application lifetime. A wait defaults to 10s for stable_for and screen and to 5s for file; delay takes none.", nil, nil, nil, false},
	{"stable_for", map[string]string{"Ready": "StableFor", "Settling": "StableFor", "Step": "StableFor", "Wait": "StableFor"}, "duration", "How long the observed state must hold without interruption: the file of app.ready or a file wait, or else the unmasked pixels. In a wait, stable_for alone is the visual condition; beside file it is how long the file must hold. On an input step it replaces settling.stable_for in the settling after that input.", nil, wait, map[string]string{"Wait": "file"}, false},
	{"after_input", map[string]string{"Settling": "AfterInput", "Step": "AfterInput"}, "boolean", "Whether input is followed by automatic settling.", nil, nil, nil, false},
	{"masks", map[string]string{"Settling": "Masks", "Wait": "Masks", "Shot": "Masks"}, "rectangles", "Client rectangles excluded from visual changes.", nil, nil, nil, false},
	{"channel", map[string]string{"Threshold": "Channel"}, "channel", "Largest permitted RGB channel delta, 0 through 255.", nil, nil, nil, false},
	{"percent", map[string]string{"Threshold": "Percent"}, "percentage", "Largest permitted changed-pixel percentage, 0 through 100.", nil, nil, nil, false},
	{"steps", map[string]string{"Scenario": "Steps", "Repeat": "Steps"}, "Step[]", "Ordered scenario actions.", []string{"Scenario", "Repeat"}, nil, nil, false},
	{"window", map[string]string{"Step": "Window"}, "window", "Step-local subject or active client for input, waits and capture; omission selects the launch subject, replaced only after destruction. Active waits up to app.timeout for the window manager to report an active application client other than the subject; it is not resized, and its shots have its own size, flattened onto opaque black like every capture. A destroyed explicit target returns to the subject.", nil, nil, nil, false},
	{"measure", map[string]string{"Step": "Measure", "RSSGrowth": "Measure"}, "metric_name", "Scenario-local metric label without the scenario prefix: an input step records its latency and resident memory under it, and rss_growth compares the first and last memory samples recorded under it. Completion is the following condition wait, or automatic settling, observed after the input: the pixels change, the approved image appears only after the input, or the file is written, or read not holding, after the input before it holds for stable_for.", []string{"RSSGrowth"}, nil, nil, false},
	{"repeat", map[string]string{"Step": "Repeat"}, "Repeat", "Repeated action sequence.", nil, step, nil, false},
	{"assert", map[string]string{"Scenario": "Assert"}, "Assert", "Machine-independent assertions checked after the steps.", nil, nil, nil, false},
	{"rss_growth", map[string]string{"Assert": "RSSGrowth"}, "RSSGrowth", "Relative resident memory growth between repeated samples.", []string{"Assert"}, nil, nil, false},
	{"at_most", map[string]string{"RSSGrowth": "AtMost"}, "ratio", "Maximum last-to-first resident memory ratio.", []string{"RSSGrowth"}, nil, nil, false},
	{"key", map[string]string{"Step": "Key"}, "chord", "Named key or chord to send, keys joined with '-' (ctrl-a, ctrl-shift-n, f10).", nil, step, nil, false},
	{"type", map[string]string{"Step": "Type"}, "string", "Literal text to type.", nil, step, nil, true},
	{"click", map[string]string{"Step": "Click"}, "point", "Client position to click.", nil, step, nil, false},
	{"button", map[string]string{"Step": "Button"}, "button", "Click button: left, right or middle.", nil, nil, nil, false},
	{"times", map[string]string{"Step": "Times"}, "clicks", "Presses the click button this many times as one click sequence: 1, or 2 for a double click.", nil, nil, nil, false},
	{"count", map[string]string{"Repeat": "Count"}, "iterations", "Number of times the repeated steps run, 1 through 1000.", []string{"Repeat"}, nil, nil, false},
	{"move", map[string]string{"Step": "Move"}, "point", "Client position to move the pointer to.", nil, step, nil, false},
	{"drag", map[string]string{"Step": "Drag"}, "drag", "Client start and end coordinates [x1,y1,x2,y2].", nil, step, nil, false},
	{"wheel", map[string]string{"Step": "Wheel"}, "wheel", "Client coordinates and signed wheel notches [x,y,notches].", nil, step, nil, false},
	{"mods", map[string]string{"Step": "Mods"}, "modifiers", "Modifier keys held during a click, move, drag or wheel: ctrl, alt, shift or super. A key holds its modifiers in its chord.", nil, nil, nil, false},
	{"wait", map[string]string{"Step": "Wait"}, "Wait", "One waiting condition: delay, stable_for, screen or file.", nil, step, nil, false},
	{"allow_blank", map[string]string{"Shot": "AllowBlank"}, "boolean", "Explicitly permit a uniform checkpoint or an entirely transparent approved image; ignores masks when checking for blank frames.", nil, nil, nil, false},
	{"shot", map[string]string{"Step": "Shot"}, "Shot", "Approved image comparison or update. With app.ready, the capture waits for the ready file to hold, and settles the screen again after a busy period.", nil, step, nil, false},
	{"delay", map[string]string{"Wait": "Delay"}, "duration", "Fixed wait, for when no observable condition exists.", nil, wait, nil, false},
	{"screen", map[string]string{"Wait": "Screen"}, "identifier", "Approved image name to wait for. Under kago snapshot update, while a later shot of the same scenario has not approved the image yet, the wait instead waits for the screen to settle, with settling's quiet interval and masks plus the wait's masks, and that shot approves it.", nil, wait, nil, false},
}

// expansionNote ends the meaning of every key whose value expands references.
const expansionNote = " ${name} references expand."

// meaning is the published meaning: the authored text, plus the expansion
// note for a key that expands references.
func (w Word) meaning() string {
	if w.Expands {
		return w.Meaning + expansionNote
	}
	return w.Meaning
}

// Vocabulary returns an independent copy of the authoritative key definitions.
func Vocabulary() []Word {
	out := make([]Word, len(vocabulary))
	for i, w := range vocabulary {
		out[i] = w
		out[i].Required = append([]string(nil), w.Required...)
		out[i].Choice = append([]string(nil), w.Choice...)
		out[i].Qualifies = maps.Clone(w.Qualifies)
		out[i].Bindings = map[string]string{}
		for scope, field := range w.Bindings {
			out[i].Bindings[scope] = field
		}
	}
	return out
}
func in(scopes []string, scope string) bool {
	for _, s := range scopes {
		if s == scope {
			return true
		}
	}
	return false
}
func scopeWords(scope string) []Word {
	var words []Word
	for _, w := range vocabulary {
		if w.Bindings[scope] != "" {
			words = append(words, w)
		}
	}
	return words
}

// wordOf returns the word spelled key.
func wordOf(key string) Word {
	for _, w := range vocabulary {
		if w.Key == key {
			return w
		}
	}
	return Word{}
}
