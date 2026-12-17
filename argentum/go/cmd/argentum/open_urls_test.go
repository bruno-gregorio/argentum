package main

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestURLsFromArgs(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	if err := os.WriteFile("my page.html", nil, 0o600); err != nil {
		t.Fatal(err)
	}
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	prefix := "file://"
	if filepath.ToSlash(cwd)[0] != '/' {
		prefix += "/"
	}
	got := urlsFromArgs([]string{"--headless=new", "https://a.example/x?y=1", "about:blank", "my page.html", "b.example", "localhost:8080/z", ""})
	want := []string{
		"https://a.example/x?y=1",
		"about:blank",
		prefix + filepath.ToSlash(cwd) + "/my%20page.html",
		"http://b.example",
		"http://localhost:8080/z",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("urlsFromArgs = %q, want %q", got, want)
	}
}
