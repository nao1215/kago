package spec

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
	// Expands reports that ${name} references in the value expand when the
	// scenario runs; parsing rejects a name no scenario can define.
	Expands bool
}

var step, input, wait, condition, copied = []string{"Step"}, []string{"Step", "Burst"}, []string{"Wait"}, []string{"Wait", "Until"}, []string{"Clipboard"}

var vocabulary = []Word{
	{"version", map[string]string{"Spec": "Version"}, "version", "Schema version, currently 1.", []string{"Spec"}, nil, false},
	{"suite", map[string]string{"Spec": "Suite"}, "Suite", "Suite report label.", nil, nil, false},
	{"vars", map[string]string{"Spec": "Vars"}, "vars", "Integers by name for the coordinates of click, move, drag, wheel and masks, which may be written as a string such as \"${top} + 12\": integers and ${name} vars joined by + or -. A var is one integer for every display, or a mapping of displays to integers (" + displayNames() + "); kago run evaluates every expression for the display it drives before any scenario starts and rejects a var without a value for that display. Names are letters, digits and _, not workdir, specdir or scenario. Vars do not expand in text.", nil, nil, false},
	{"vars_from", map[string]string{"Spec": "VarsFrom"}, "spec_file", "File of more vars in the format of vars, resolved relative to the spec file's directory unless absolute, so specs can share one definition. A name it defines must not also be in vars.", nil, nil, false},
	{"app", map[string]string{"Spec": "App", "Scenario": "App"}, "App", "Application launch configuration. A scenario's app overrides the suite's key by key: env merges name by name, another written list or object replaces the suite's whole value, and idle: false or quit: false removes the suite's. command and size are required once merged.", nil, nil, false},
	{"settling", map[string]string{"Spec": "Settling", "Scenario": "Settling"}, "Settling", "Automatic visual settling after launch and input. A scenario's settling overrides the suite's key by key.", nil, nil, false},
	{"threshold", map[string]string{"Spec": "Threshold", "Shot": "Threshold", "Remember": "Threshold"}, "Threshold", "Allowed channel delta and changed-pixel percentage. A screen wait compares with the threshold of the shot it names.", nil, nil, false},
	{"scenarios", map[string]string{"Spec": "Scenarios"}, "Scenario[]", "Isolated scenarios to execute.", []string{"Spec"}, nil, false},
	{"name", map[string]string{"Suite": "Name", "Scenario": "Name", "Shot": "Name", "Remember": "Name", "Record": "Name"}, "identifier", "Filesystem-safe identifier that labels the object. A record's name is a metric label, read in lowercase.", []string{"Scenario", "Shot", "Remember", "Suite", "Record"}, nil, false},
	{"command", map[string]string{"App": "Command", "Exec": "Command"}, "string", "Program to launch, or the command exec runs: split into words with shell quoting and executed directly, unless shell is true.", []string{"Exec"}, nil, true},
	{"shell", map[string]string{"App": "Shell", "Exec": "Shell"}, "boolean", "Runs command through /bin/sh -c, for pipes, redirects and shell expansion; on Windows through %SystemRoot%\\System32\\cmd.exe /S /C, which receives the command as written. KAGO_SHELL, kago's own environment variable, names another shell by its absolute path; a POSIX shell on Windows reads the command from KAGO_SHELL_COMMAND, since Git for Windows' sh would glob an argument and lose its backslashes.", nil, nil, false},
	{"env", map[string]string{"App": "Env"}, "strings", "Application environment. A scenario's env merges over the suite's name by name. Unless set here, HOME is ${workdir}/home and XDG_CONFIG_HOME, XDG_DATA_HOME, XDG_CACHE_HOME and XDG_STATE_HOME are home/.config, home/.local/share, home/.cache and home/.local/state under it, on Windows USERPROFILE is the same home and APPDATA and LOCALAPPDATA are home/AppData/Roaming and home/AppData/Local, all created empty before the fixtures; DBUS_SESSION_BUS_ADDRESS is not inherited. On Linux, unless set here, LANG is C.UTF-8, TZ is UTC, GDK_SCALE and QT_SCALE_FACTOR are 1, and the host's LANGUAGE and LC_ entries are not inherited, so an image approved on one machine matches on another.", nil, nil, true},
	{"cwd", map[string]string{"App": "Cwd"}, "dir", "Application working directory: an absolute directory, or a directory inside the scenario workdir.", nil, nil, true},
	{"window_title", map[string]string{"App": "WindowTitle"}, "regexp", "Go regular expression filtering eligible initial or replacement subject titles. Omission accepts any title; focus changes never replace a live subject.", nil, nil, false},
	{"size", map[string]string{"App": "Size"}, "size", "Initial client width and height in logical pixels. This size sets the approved image directory and the upper bounds for resize.", nil, nil, false},
	{"idle", map[string]string{"App": "Idle"}, "Idle", "Probe on a file the application writes while it is idle: the steps start once the file is a non-empty regular file, or equals the given text; every input waits for it to hold, at once when it has held for stable_for since its last write, and resize, shot, remember and same_as wait for it to hold again. In a scenario, false removes the suite's probe.", nil, nil, false},
	{"quit", map[string]string{"App": "Quit"}, "Quit", "Clean exit protocol: when the scenario ends kago creates the file and waits up to timeout for the application to exit. Without it kago asks the application to close its windows and waits one second, then sends SIGTERM, then SIGKILL after one second. In a scenario, false removes the suite's protocol.", nil, nil, false},
	{"fixtures", map[string]string{"App": "Fixtures"}, "Fixture[]", "Files written into the scenario workdir before launch, each from inline content or copied from a file beside the spec.", nil, nil, false},
	{"path", map[string]string{"Fixture": "Path"}, "workdir_file", "The file to create in the scenario workdir.", []string{"Fixture"}, nil, true},
	{"content", map[string]string{"Fixture": "Content"}, "string", "Inline text content of the file.", nil, nil, true},
	{"from", map[string]string{"Fixture": "From"}, "spec_file", "Copies an existing file, resolved relative to the spec file's directory unless absolute.", nil, nil, true},
	{"file", map[string]string{"Idle": "File", "Quit": "File", "Wait": "File", "Until": "File"}, "workdir_file", "File in the scenario workdir. app.idle and a file wait read it and hold once it is a non-empty regular file, or equals the given text (a symbolic link, a directory or a FIFO there does not hold, and the timeout names it); app.quit creates it to ask the application to quit.", []string{"Idle", "Quit"}, condition, true},
	{"equals", map[string]string{"Idle": "Equals", "Wait": "Equals", "Until": "Equals"}, "string", "Text the file must equal, with CRLF read as LF and one trailing newline ignored on both sides; an empty value requires an empty file, and without equals any non-empty content holds.", nil, nil, true},
	{"timeout", map[string]string{"App": "Timeout", "Idle": "Timeout", "Quit": "Timeout", "Settling": "Timeout", "Wait": "Timeout", "Until": "Timeout", "Exec": "Timeout"}, "duration", "Maximum time allowed for the condition, the application's exit, each driver operation, or an exec command; does not limit the application lifetime. A wait defaults to 10s for pixels and screen and to 5s for file and output; delay takes none; exec defaults to 10s.", nil, nil, false},
	{"stable_for", map[string]string{"Idle": "StableFor", "Settling": "StableFor", "Step": "StableFor", "Wait": "StableFor", "Until": "StableFor"}, "duration", "How long the observed state must hold without interruption: the file of app.idle, the condition a wait selects (file, screen or pixels), or the unmasked pixels of settling. A pixels wait without it holds for settling.stable_for, and a file or screen wait holds at once. On an input step it replaces settling.stable_for in the settling after that input, which must not be turned off.", nil, nil, false},
	{"after_input", map[string]string{"Settling": "AfterInput", "Step": "AfterInput"}, "boolean", "Whether input is followed by automatic settling.", nil, nil, false},
	{"masks", map[string]string{"Settling": "Masks", "Wait": "Masks", "Shot": "Masks", "Remember": "Masks", "Until": "Masks"}, "rectangles", "Client rectangles excluded from visual changes: in settling, in a pixels wait, or in a shot or remember and comparisons using that capture.", nil, nil, false},
	{"channel", map[string]string{"Threshold": "Channel"}, "channel", "Largest permitted RGB channel delta, 0 through 255.", nil, nil, false},
	{"percent", map[string]string{"Threshold": "Percent"}, "percentage", "Largest permitted changed-pixel percentage, 0 through 100.", nil, nil, false},
	{"steps", map[string]string{"Scenario": "Steps", "Repeat": "Steps"}, "Step[]", "Ordered scenario actions.", []string{"Scenario", "Repeat"}, nil, false},
	{"window", map[string]string{"Step": "Window"}, "window", "Step-local subject or active client for input, waits and capture; omission selects the launch subject, replaced only after destruction. Active waits up to app.timeout for the window manager to report an active application client other than the subject; it is not resized, and its shots have its own size, flattened onto opaque black like every capture. A destroyed or hidden explicit target, such as a dialog the application closed, returns to the subject.", nil, nil, false},
	{"record", map[string]string{"Step": "Record", "RSSGrowth": "Record"}, "Record", "Records an input's latency and resident memory under a scenario-local metric label without the scenario prefix. record: NAME measures through the input's automatic settling; record: {name, until} ends at the until condition, which replaces that settling. Either way completion is observed after the input: the pixels change, the approved image appears only after the input, or the file is written, or read not holding, after the input before it holds for stable_for. In rss_growth it names the record whose first and last memory samples are compared.", []string{"RSSGrowth"}, nil, false},
	{"until", map[string]string{"Record": "Until"}, "Until", "Condition that ends a record: a file, screen or pixels wait polled after the input in place of its automatic settling.", nil, nil, false},
	{"repeat", map[string]string{"Step": "Repeat"}, "Repeat", "Repeated action sequence.", nil, step, false},
	{"assert", map[string]string{"Scenario": "Assert"}, "Assert", "Machine-independent assertions checked after the steps.", nil, nil, false},
	{"rss_growth", map[string]string{"Assert": "RSSGrowth"}, "RSSGrowth", "Relative resident memory growth between the first and last samples of one record.", []string{"Assert"}, nil, false},
	{"lte", map[string]string{"RSSGrowth": "Lte"}, "ratio", "Largest last-to-first resident memory ratio accepted, inclusive.", []string{"RSSGrowth"}, nil, false},
	{"key", map[string]string{"Step": "Key", "Burst": "Key"}, "chord", "Send a key such as f10 or join keys with '-' as in cmdorctrl-shift-n. Use cmdorctrl for Command on macOS and Control on Windows and Linux.", nil, input, false},
	{"type", map[string]string{"Step": "Type", "Burst": "Type"}, "string", "Literal text to type.", nil, input, true},
	{"click", map[string]string{"Step": "Click", "Burst": "Click"}, "point", "Client position to click.", nil, input, false},
	{"button", map[string]string{"Step": "Button", "Burst": "Button"}, "button", "Click button: left, right or middle.", nil, nil, false},
	{"times", map[string]string{"Step": "Times", "Burst": "Times"}, "clicks", "Presses the click button this many times as one click sequence: 1, or 2 for a double click.", nil, nil, false},
	{"count", map[string]string{"Repeat": "Count"}, "iterations", "Number of times the repeated steps run, 1 through 1000.", []string{"Repeat"}, nil, false},
	{"move", map[string]string{"Step": "Move", "Burst": "Move"}, "point", "Client position to move the pointer to.", nil, input, false},
	{"drag", map[string]string{"Step": "Drag", "Burst": "Drag"}, "drag", "Client start and end coordinates [x1,y1,x2,y2].", nil, input, false},
	{"wheel", map[string]string{"Step": "Wheel", "Burst": "Wheel"}, "wheel", "Client coordinates and signed wheel notches [x,y,notches].", nil, input, false},
	{"mods", map[string]string{"Step": "Mods", "Burst": "Mods"}, "modifiers", "Hold ctrl, alt, shift, super or cmdorctrl during a click, move, drag or wheel. Use cmdorctrl for Command on macOS and Control on Windows and Linux. Write key modifiers in the chord.", nil, nil, false},
	{"wait", map[string]string{"Step": "Wait"}, "Wait", "One waiting condition: delay, pixels, screen, file or output; all but delay take timeout, and pixels, screen and file also stable_for.", nil, step, false},
	{"allow_blank", map[string]string{"Shot": "AllowBlank", "Remember": "AllowBlank"}, "boolean", "Explicitly permit a uniform checkpoint or an entirely transparent approved image; ignores masks when checking for blank frames.", nil, nil, false},
	{"exec", map[string]string{"Step": "Exec"}, "Exec", "Runs one command on the host while the application keeps running, in the scenario workdir with the application's environment, so a scenario can test what the application does when files change underneath it: a file removed, moved, touched or made unreadable. A command that exits with a non-zero status or outlives its timeout fails the step. The step does not settle; wait for the application's reaction with a later wait or shot. Write the command alone, or {command, shell, timeout}.", nil, step, false},
	{"clipboard", map[string]string{"Step": "Clipboard"}, "Clipboard", "Replaces what the clipboard holds, as a copy in another application does, so a scenario can test what the application does with a paste: write text, image or files. A later key such as cmdorctrl-v pastes it. It stays across a restart, until a later clipboard step or a copy in the application. The step does not settle. On Windows and macOS it is the clipboard of the desktop kago runs on, whose content is lost.", nil, step, false},
	{"text", map[string]string{"Clipboard": "Text"}, "string", "Text to copy.", nil, copied, true},
	{"image", map[string]string{"Clipboard": "Image"}, "spec_file", "PNG file to copy as a picture, as an image copied in a browser is, resolved relative to the spec file's directory unless absolute.", nil, copied, true},
	{"files", map[string]string{"Clipboard": "Files"}, "workdir_files", "Files or folders in the scenario workdir to copy as a file manager does. They must exist when the step runs.", nil, copied, true},
	{"restart", map[string]string{"Step": "Restart"}, "Restart", "Ends the application as kago does when the scenario ends, through app.quit or the close request, and starts it again in the same workdir, so a scenario can check what the application keeps across a restart: its saved state, its session, its database. kago removes the files of app.quit and app.idle first and waits for the restarted application as for the first launch. Write restart: {}.", nil, step, false},
	{"burst", map[string]string{"Step": "Burst"}, "Burst[]", "Inputs sent back to back, for what an application does when input arrives faster than it draws: kago waits for app.idle once before the first input, settles once after the last, and sends the others without waiting between them. Each input is key, type, click, move, drag or wheel, with its button, times and mods; only these inputs belong in a burst.", nil, step, false},
	{"resize", map[string]string{"Step": "Resize"}, "size", "Set the subject client area to [width, height] in logical pixels, each at most its app.size value. Wait for app.idle before the change, allow app.timeout to reach the size, then wait for settling. The size holds until another resize or a restart, which restores app.size.", nil, step, false},
	{"remember", map[string]string{"Step": "Remember"}, "Remember", "Capture a reference for same_as after app.idle, without an approved image. Write a name or the same fields as shot. Both share one set of names per scenario.", nil, step, false},
	{"same_as", map[string]string{"Step": "SameAs"}, "identifier", "After app.idle, compare with the most recent actual capture of an earlier remember or shot in this scenario execution, using its masks and threshold. References survive restart. Different dimensions fail, and snapshot update still compares.", nil, step, false},
	{"shot", map[string]string{"Step": "Shot"}, "Shot", "Approved image comparison or update. With app.idle, the capture waits for the idle file to hold, and settles the screen again after a busy period.", nil, step, false},
	{"pixels", map[string]string{"Wait": "Pixels", "Until": "Pixels"}, "pixels", "Visual condition: unchanged waits until the unmasked pixels stay unchanged for stable_for.", nil, condition, false},
	{"output", map[string]string{"Wait": "Output"}, "regexp", "Go regular expression the application's standard output and error, written since the scenario started, must match; the wait ends when they do, or fails at timeout (default 5s) and quotes the end of the output. Use it for what the application reports only in its output, such as a save that failed.", nil, wait, false},
	{"delay", map[string]string{"Wait": "Delay"}, "duration", "Fixed wait, for when no observable condition exists.", nil, wait, false},
	{"screen", map[string]string{"Wait": "Screen", "Until": "Screen"}, "identifier", "Name of a shot of the same scenario whose approved image to wait for, compared with that shot's masks and threshold. Under kago snapshot update, until that shot approves the image in this run, the wait instead waits for the screen to settle, with settling's masks plus the shot's, for stable_for or else settling.stable_for, and the shot then approves what it captures.", nil, condition, false},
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

// scopeKeys returns the keys of scope in vocabulary order.
func scopeKeys(scope string) []string {
	var keys []string
	for _, w := range scopeWords(scope) {
		keys = append(keys, w.Key)
	}
	return keys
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
