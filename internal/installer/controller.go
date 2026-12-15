// SPDX-License-Identifier: BSD-3-Clause

package installer

import (
	"errors"
	"fmt"
	"io"
	"time"
)

// Controller is the unprivileged side: it asks the system for administrator
// rights, starts the privileged mode, and reports success only when the
// helper's socket agrees with it.
type Controller struct {
	// Start runs the installer's own executable as root with the one action
	// and returns the pipe of its output. It asks the person (the system's
	// authorization dialog).
	Start func(action string) (io.ReadCloser, error)
	// PlaceApp copies the app into a folder the person owns, unprivileged.
	PlaceApp func(dest string) error
	// RemoveApp removes the app from such a folder, unprivileged.
	RemoveApp func(dest string) error
	// Available reports whether the helper's socket answers.
	Available func() bool
	// Wait is how long the helper has to answer after an install, Every how
	// often it is asked, by the clock Now (time.Now when nil): elapsed time,
	// not a count of sleeps, ends the wait. Sleep is time.Sleep.
	Wait, Every time.Duration
	Now         func() time.Time
	Sleep       func(time.Duration)
	// Step is told each step as it is reported; may be nil.
	Step func(string)
}

// ErrNotListening is an install that finished but whose helper never answered.
var ErrNotListening = errors.New("the helper was installed but does not answer on its socket")

// Install installs the app into dest and returns nil only when the privileged
// part answered OK and the helper then answered on its socket.
//
// For SystemApplications the privileged mode copies the app (root:wheel). For
// any other folder the app is placed first by the unprivileged PlaceApp, which
// validates dest, and the privileged mode then installs only the helper, from
// the source app, into the root-owned /Library/PrivilegedHelperTools. No path
// ever reaches the privileged mode.
func (c *Controller) Install(dest string) error {
	action := ActionInstall
	if dest != SystemApplications {
		if c.PlaceApp == nil {
			return errors.New("no way to place the app in " + dest)
		}
		if err := c.PlaceApp(dest); err != nil {
			return err
		}
		action = ActionInstallHelper
	}
	if err := c.run(action); err != nil {
		return err
	}
	now := c.Now
	if now == nil {
		now = time.Now
	}
	start := now()
	for {
		if c.Available() {
			return nil
		}
		if now().Sub(start) >= c.Wait {
			return ErrNotListening
		}
		c.Sleep(c.Every)
	}
}

// Uninstall removes and returns nil only when the helper no longer answers.
// For the system's Applications folder the privileged part also removes the
// app there; for a folder of the person's only that folder's app is removed
// (by the person), and /Applications, which may hold another installation, is
// left alone.
func (c *Controller) Uninstall(dest string) error {
	action := ActionUninstall
	if dest != SystemApplications {
		action = ActionUninstallHelper
	}
	if err := c.run(action); err != nil {
		return err
	}
	if dest != SystemApplications && c.RemoveApp != nil {
		if err := c.RemoveApp(dest); err != nil {
			return err
		}
	}
	if c.Available() {
		return errors.New("the helper still answers on its socket")
	}
	return nil
}

func (c *Controller) run(action string) error {
	r, err := c.Start(action)
	if err != nil {
		return err
	}
	defer r.Close()
	steps, err := Outcome(r)
	if c.Step != nil {
		for _, s := range steps {
			c.Step(s)
		}
	}
	if err != nil {
		return fmt.Errorf("%s: %w", action, err)
	}
	return nil
}
