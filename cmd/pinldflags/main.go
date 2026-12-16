// SPDX-License-Identifier: BSD-3-Clause

// Command pinldflags prints the linker flags that bake into the installer the
// SHA-256 of the helper it installs (and of the helper.json it installs with),
// and writes that helper.json. `task bundle:installer` runs it on the signed
// helper of dist/Claimward.app, so the digest is of the bytes that ship.
//
//	pinldflags -helper dist/Claimward.app/Contents/MacOS/claimward-helper \
//	    [-servers helper.json -config-out "Installer.app/Contents/Resources/helper.json"]
package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/claimward/claimward-vpn-app-osx/internal/installer"
)

// pkg is the import path of the package that holds the pinned variables.
const pkg = "github.com/claimward/claimward-vpn-app-osx/internal/installer"

var osExit = os.Exit

func main() {
	if err := run(os.Args[1:], os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "pinldflags:", err)
		osExit(1)
	}
}

func sum(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

func run(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("pinldflags", flag.ContinueOnError)
	fs.SetOutput(stderr)
	helper := fs.String("helper", "", "the signed helper executable the installer will install")
	servers := fs.String("servers", "", "a helper.json listing the servers to approve in advance (optional)")
	out := fs.String("config-out", "", "where to write the validated helper.json (required with -servers)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	if *helper == "" {
		return errors.New("-helper is required")
	}
	if (*servers == "") != (*out == "") {
		return errors.New("-servers and -config-out go together")
	}
	b, err := os.ReadFile(*helper)
	if err != nil {
		return err
	}
	flags := fmt.Sprintf("-X %s.pinnedHelper=%s", pkg, sum(b))
	if *servers != "" {
		in, err := os.ReadFile(*servers)
		if err != nil {
			return err
		}
		list, err := installer.ParseServers(in)
		if err != nil {
			return fmt.Errorf("%s: %w", *servers, err)
		}
		// The file that ships is the canonical one, and its digest is of the
		// bytes written.
		cfg := installer.ConfigFile(list)
		if err := os.WriteFile(*out, cfg, 0o644); err != nil {
			return err
		}
		flags += fmt.Sprintf(" -X %s.pinnedConfig=%s", pkg, sum(cfg))
	}
	_, err = fmt.Fprintln(stdout, flags)
	return err
}
