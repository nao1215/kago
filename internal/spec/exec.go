package spec

import "time"

// Exec is one command run on the host in the scenario workdir, with the
// application's environment, while the application keeps running.
type Exec struct {
	// Command is the command to run.
	Command string `json:"command,omitempty"`
	// Shell runs the command through the shell of shell: true (see CommandLine).
	Shell bool `json:"shell,omitempty"`
	// Timeout bounds the command; zero means ExecTimeout.
	Timeout Duration `json:"timeout,omitzero"`
}

// ExecTimeout bounds an exec command without a timeout, as atago's does.
const ExecTimeout = 10 * time.Second
