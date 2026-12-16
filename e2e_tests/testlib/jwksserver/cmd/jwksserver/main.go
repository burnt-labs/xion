// Command jwksserver serves a test JWKS over TLS from a data directory; see
// package jwksserver.
package main

import (
	"flag"
	"log"
	"os"

	"github.com/burnt-labs/xion/e2e_tests/testlib/jwksserver"
)

func main() {
	addr := flag.String("addr", jwksserver.DefaultAddr, "listen address")
	dir := flag.String("dir", "/data", "data directory (state, certificate, key)")
	flag.Parse()

	logger := log.New(os.Stdout, "jwksserver: ", log.LstdFlags|log.Lmicroseconds)
	if err := jwksserver.Serve(*addr, *dir, logger); err != nil {
		logger.Fatal(err)
	}
}
