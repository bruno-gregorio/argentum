package main

import (
	"flag"
	"fmt"
	"log"
	"net/http"

	"github.com/bruno-gregorio/argentum/argentum/go/internal/detectserver"
)

func main() {
	addr := flag.String("addr", "127.0.0.1:8787", "listen address for mock detection server")
	flag.Parse()

	baseURL := "http://" + *addr
	fmt.Printf("Argentum mock detection server listening on %s\n", baseURL)
	fmt.Printf("  Dashboard:    %s/\n", baseURL)
	fmt.Printf("  Automation:   %s/sites/automation\n", baseURL)
	fmt.Printf("  Identity:     %s/sites/identity\n", baseURL)
	fmt.Printf("  Hardware:     %s/sites/hardware\n", baseURL)
	fmt.Printf("  Graphics:     %s/sites/graphics\n", baseURL)
	fmt.Printf("  Audio/Media:  %s/sites/audio-media\n", baseURL)
	fmt.Printf("  Network/Geo:  %s/sites/network-geo\n", baseURL)

	log.Fatal(http.ListenAndServe(*addr, detectserver.NewHandler()))
}

