//go:build windows

package runtime

import "syscall"

// signalNames is the set of signals Go declares on Windows. A Windows container
// is a compute process, not a POSIX process: there is no signal delivery, so
// containerd's runhcs shim only distinguishes the values that mean "terminate
// politely" from the one that means "kill now". The rest of the POSIX names
// (USR1, USR2, CHLD, CONT, STOP, TSTP, WINCH) have no meaning here and Go does
// not even declare the constants, so parseSignal rejects them instead of
// pretending to deliver them.
var signalNames = map[string]syscall.Signal{
	"HUP": syscall.SIGHUP, "INT": syscall.SIGINT, "QUIT": syscall.SIGQUIT,
	"KILL": syscall.SIGKILL, "PIPE": syscall.SIGPIPE, "ALRM": syscall.SIGALRM,
	"TERM": syscall.SIGTERM,
}
