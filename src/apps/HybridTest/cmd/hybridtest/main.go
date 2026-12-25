// Command hybridtest tests an Exchange hybrid deployment (Exchange Server
// on-premises plus Exchange Online) from the client side: Autodiscover and
// its hybrid redirect, mailbox logon, cross-premises mail flow and free/busy.
package main

import (
	"os"

	"github.com/ehlo-pl/gomailtesttool/apps/HybridTest/internal/cli"
)

func main() {
	os.Exit(cli.Execute())
}
