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
	// Available reports whether the helper's socket answers.
	Available func() bool
	// Wait is how long the helper has to answer after an install, Every how
	// often it is asked. Sleep is time.Sleep.
	Wait, Every time.Duration
	Sleep       func(time.Duration)
	// Step is told each step as it is reported; may be nil.
	Step func(string)
}

// ErrNotListening is an install that finished but whose helper never answered.
var ErrNotListening = errors.New("the helper was installed but does not answer on its socket")

// Install installs and returns nil only when the privileged part answered OK
// and the helper then answered on its socket.
func (c *Controller) Install() error {
	if err := c.run(ActionInstall); err != nil {
		return err
	}
	deadline := time.Duration(0)
	for {
		if c.Available() {
			return nil
		}
		if deadline >= c.Wait {
			return ErrNotListening
		}
		c.Sleep(c.Every)
		deadline += c.Every
	}
}

// Uninstall removes and returns nil only when the helper no longer answers.
func (c *Controller) Uninstall() error {
	if err := c.run(ActionUninstall); err != nil {
		return err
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
