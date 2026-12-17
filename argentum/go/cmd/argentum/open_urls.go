package main

import (
	"context"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/bruno-gregorio/argentum/argentum/go/internal/mcp"
)

// A scheme needs two characters, so a Windows drive letter is not one, and "host:port" is an address.
var (
	urlScheme = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9+.-]+:`)
	hostPort  = regexp.MustCompile(`^[^/:]+:[0-9]+(/|$)`)
)

// urlsFromArgs returns the pages named on a Chromium command line as absolute URLs, since the
// running instance has its own working directory.
func urlsFromArgs(args []string) []string {
	var urls []string
	for _, arg := range args {
		switch {
		case arg == "" || strings.HasPrefix(arg, "-"):
			continue
		case urlScheme.MatchString(arg) && !hostPort.MatchString(arg):
			urls = append(urls, arg)
			continue
		}
		if abs, err := filepath.Abs(arg); err == nil {
			if _, err := os.Stat(abs); err == nil {
				path := filepath.ToSlash(abs)
				if !strings.HasPrefix(path, "/") {
					path = "/" + path
				}
				urls = append(urls, (&url.URL{Scheme: "file", Path: path}).String())
				continue
			}
		}
		urls = append(urls, "http://"+arg)
	}
	return urls
}

// handOffToRunning opens this launch's pages in the instance already serving port.
func handOffToRunning(port int, args []string, log io.Writer) int {
	urls := urlsFromArgs(args)
	if len(urls) == 0 {
		return 0
	}
	if err := mcp.OpenInRunning(context.Background(), port, urls); err != nil {
		_, _ = fmt.Fprintf(log, "argentum: could not open %s in the running instance: %v\n", strings.Join(urls, " "), err)
		return 1
	}
	return 0
}
