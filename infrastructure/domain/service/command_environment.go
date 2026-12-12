package service

// CommandEnvironment resolves the environment one-shot commands and
// terminal sessions run with. Both use the same port.
type CommandEnvironment interface {
	Environ() []string
}
