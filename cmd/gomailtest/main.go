package main

import (
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/ehlo-pl/gomailtesttool/internal/common/errclass"
	"github.com/ehlo-pl/gomailtesttool/internal/common/oneline"
	"github.com/ehlo-pl/gomailtesttool/internal/common/quiet"
	"github.com/ehlo-pl/gomailtesttool/internal/queue"
	"github.com/spf13/cobra"
)

func main() {
	cmd, err := Execute()

	// An invalid flag ends the command before the mode is switched on.
	if oneline.Enabled() || err != nil && onelineRequested(cmd, os.Args[1:]) {
		oneline.Print(quiet.Terminal(), commandName(cmd), err)
	} else if err != nil && !quiet.Enabled() && !queue.IsQueued(err) { // a queued message was already reported
		reportError(quiet.ErrorOutput(), cmd, err)
	}
	if queue.IsQueued(err) {
		os.Exit(queue.ExitQueued)
	}
	if err != nil {
		os.Exit(1)
	}
}

// reportError prints err once. The command's flags follow only when the error
// does not already tell the user what went wrong (see errclass).
func reportError(w io.Writer, cmd *cobra.Command, err error) {
	_, _ = fmt.Fprintf(w, "Error: %s\n", errclass.Describe(err))

	if kind, _ := errclass.Classify(err); kind != errclass.Unknown {
		return
	}
	if strings.HasPrefix(err.Error(), "unknown command ") {
		_, _ = fmt.Fprintf(w, "Run '%s --help' for usage.\n", cmd.CommandPath())
		return
	}
	_, _ = fmt.Fprintf(w, "%s\n", cmd.UsageString())
}
