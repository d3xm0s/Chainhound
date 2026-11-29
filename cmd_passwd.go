package main

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"

	"github.com/d3xm0s/chainhound/internal/access"
	"github.com/d3xm0s/chainhound/internal/store"
)

// cmdPasswd - set, change or remove the dashboard password
func cmdPasswd(args []string) error {
	fs := flag.NewFlagSet("passwd", flag.ExitOnError)
	clear := fs.Bool("clear", false, "remove the password and turn protection off")
	fromStdin := fs.Bool("stdin", false, "read the new password from standard input instead of asking for it")
	fs.Parse(reorderArgs(args))
	if fs.NArg() > 0 {
		return errors.New("usage: chainhound passwd [-clear] [-stdin] - the password is never passed as an argument")
	}
	dir, err := store.Dir("")
	if err != nil {
		return err
	}

	if *clear {
		removed, err := access.ClearPassword(dir)
		if err != nil {
			return err
		}
		if removed {
			fmt.Println("[passwd] password removed - the dashboard is open again on loopback addresses")
		} else {
			fmt.Println("[passwd] no password was set")
		}
		return nil
	}

	var password string
	if *fromStdin {
		line, err := bufio.NewReader(io.LimitReader(os.Stdin, 4096)).ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return err
		}
		password = strings.TrimRight(line, "\r\n")
		if err := access.CheckPassword(password); err != nil {
			return err
		}
	} else {
		if !isTerminal(os.Stdin) {
			return errors.New("standard input is not a terminal: pipe the password and pass -stdin")
		}
		if access.HasPassword(dir) {
			fmt.Println("[passwd] a password is already set, the new one replaces it and ends every open session")
		}
		first, err := readSecret(fmt.Sprintf("New password (at least %d characters): ", access.MinPassword))
		if err != nil {
			return err
		}
		if err := access.CheckPassword(first); err != nil {
			return err
		}
		second, err := readSecret("Repeat it: ")
		if err != nil {
			return err
		}
		if first != second {
			return errors.New("the two entries differ, nothing was changed")
		}
		password = first
	}

	fmt.Println("[passwd] deriving the key, this takes a moment")
	if err := access.SetPassword(dir, password); err != nil {
		return err
	}
	fmt.Printf("[passwd] password saved in %s - the dashboard now asks for it at /login\n", dir)
	return nil
}

func isTerminal(f *os.File) bool {
	info, err := f.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}

// readSecret - read one line from the terminal without showing it. Echo is
// switched through stty, which every POSIX system has; where it is missing
// the caller is pointed to -stdin instead of typing a password in the open.
func readSecret(prompt string) (string, error) {
	stty := func(arg string) error {
		cmd := exec.Command("stty", arg)
		cmd.Stdin = os.Stdin
		return cmd.Run()
	}
	if err := stty("-echo"); err != nil {
		return "", errors.New("cannot hide typed characters on this terminal: pipe the password and pass -stdin")
	}
	interrupted := make(chan os.Signal, 1)
	signal.Notify(interrupted, os.Interrupt, syscall.SIGTERM)
	done := make(chan struct{})
	go func() {
		select {
		case <-interrupted:
			stty("echo")
			fmt.Println()
			os.Exit(130)
		case <-done:
		}
	}()
	fmt.Print(prompt)
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	close(done)
	signal.Stop(interrupted)
	stty("echo")
	fmt.Println()
	if err != nil && !(errors.Is(err, io.EOF) && line != "") {
		return "", errors.New("no password was entered")
	}
	return strings.TrimRight(line, "\r\n"), nil
}
