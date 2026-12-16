// SPDX-License-Identifier: BSD-3-Clause

// Command probe is the guest-side helper of the installer end-to-end test
// (see e2e/installer_e2e_test.go). It is cross-built by the test and copied
// into the throwaway VM; it is not shipped.
//
//	probe available        exit 0 if the helper answers on its socket, else 1
//	probe flip FILE OFFSET invert the bits of one byte of FILE, in place
package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"

	"github.com/claimward/claimward-vpn-client/pkg/helperclient"
)

// available is a seam: the real answer needs a running helper.
var available = func() bool { return helperclient.New("").Available() }

func main() { os.Exit(run(os.Args[1:], os.Stdout)) }

func run(args []string, out io.Writer) int {
	switch {
	case len(args) == 1 && args[0] == "available":
		if available() {
			fmt.Fprintln(out, "helper answers")
			return 0
		}
		fmt.Fprintln(out, "helper does not answer")
		return 1
	case len(args) == 3 && args[0] == "flip":
		off, err := strconv.ParseInt(args[2], 10, 64)
		if err != nil || off < 0 {
			fmt.Fprintln(out, "bad offset")
			return 2
		}
		if err := flip(args[1], off); err != nil {
			fmt.Fprintln(out, err)
			return 1
		}
		fmt.Fprintf(out, "flipped byte %d of %s\n", off, args[1])
		return 0
	}
	fmt.Fprintln(out, "usage: probe available | probe flip FILE OFFSET")
	return 2
}

// flip inverts the byte at off, keeping the file's mode and length.
func flip(path string, off int64) error {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	var b [1]byte
	if _, err := f.ReadAt(b[:], off); err != nil {
		return errors.Join(err, f.Close())
	}
	b[0] ^= 0xFF
	_, err = f.WriteAt(b[:], off)
	return errors.Join(err, f.Close())
}
