package logdriver

import (
	"fmt"
	"os"
)

// Main is the entry point of `conman-agent log-driver <dir>`. containerd passes
// the log directory as the value of the binary:// URI query key log-driver,
// which becomes argv[2]; the container identity comes from the environment.
func Main(args []string) int {
	if len(args) < 1 || args[0] == "" {
		fmt.Fprintln(os.Stderr, "usage: conman-agent log-driver <log-dir>")
		return 2
	}
	stdout := os.NewFile(3, "CONTAINER_STDOUT")
	stderr := os.NewFile(4, "CONTAINER_STDERR")
	wait := os.NewFile(5, "CONTAINER_WAIT")
	ready := func() error { return wait.Close() }
	if err := Serve(args[0], os.Getenv("CONTAINER_NAMESPACE"), os.Getenv("CONTAINER_ID"), stdout, stderr, ready); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return 0
}
