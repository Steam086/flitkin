package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"strconv"
	"time"

	"flitkin/internal/cli"
	"flitkin/internal/diag"
	"flitkin/internal/i18n"
	"flitkin/internal/ipc"
	"golang.org/x/term"
)

func main() {
	dir, err := ipc.ConfigDir()
	if len(os.Args) > 1 && os.Args[1] == "--service-check" {
		if err != nil || !checkService(dir, os.Args[2:]) {
			os.Exit(1)
		}
		return
	}
	locale := i18n.LoadCLI(dir)
	if override, set, err := cli.LanguageOverride(os.Args[1:]); set && err == nil {
		locale = override
	}
	i18n.SetLanguage(locale)
	os.Exit(diag.Run(dir, diag.CLI, func() int {
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
		code := cli.Run(ctx, os.Args[1:], os.Stdin, os.Stdout, os.Stderr, term.IsTerminal(int(os.Stdin.Fd())) && term.IsTerminal(int(os.Stderr.Fd())) && term.IsTerminal(int(os.Stdout.Fd())))
		stop()
		return code
	}))
}

func checkService(dir string, args []string) bool {
	if len(args) != 2 || (args[0] != "ready" && args[0] != "prepare") {
		return false
	}
	pid, err := strconv.Atoi(args[1])
	if err != nil || pid <= 0 {
		return false
	}
	client, err := ipc.New(dir)
	if err != nil {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	st, err := client.CheckService(ctx, pid, args[0] == "prepare")
	if err != nil {
		return false
	}
	_, err = fmt.Printf("%s %t\n", st.LocalPin, st.TailAvailable)
	return err == nil
}
