// SPDX-License-Identifier: BSD-3-Clause
//
// The installer window's view-model: the text every pane shows, as
// go-widgets/mvvm observables. It never references a widget; view.go binds each
// observable to its widget through go-widgets/mvvmtk, and is the only writer of
// widget state (the binders), so the window passes go-widgets/mvvmlint.

package main

import "github.com/go-widgets/mvvm"

// viewModel is what the window shows.
type viewModel struct {
	// Title is the right pane's heading; Next the label of the main button.
	Title, Next *mvvm.Observable[string]
	// Message is the Install pane's line; Summary the Summary pane's.
	Message, Summary *mvvm.Observable[string]
	// FreeText is the free space line, DestNote a refused destination's reason.
	FreeText, DestNote *mvvm.Observable[string]
	// Steps are the left list's lines, the current one marked.
	Steps [len(stepNames)]*mvvm.Observable[string]
	// Radios are the destination choices' lines, the selected one marked.
	Radios []*mvvm.Observable[string]
}

func newViewModel() *viewModel {
	vm := &viewModel{
		Title:    mvvm.NewObservable(""),
		Next:     mvvm.NewObservable("Continue"),
		Message:  mvvm.NewObservable(""),
		Summary:  mvvm.NewObservable(""),
		FreeText: mvvm.NewObservable(""),
		DestNote: mvvm.NewObservable(""),
	}
	for i, n := range stepNames {
		vm.Steps[i] = mvvm.NewObservable(n)
	}
	return vm
}

// addRadio appends a destination line and returns its observable.
func (vm *viewModel) addRadio(text string) *mvvm.Observable[string] {
	o := mvvm.NewObservable(text)
	vm.Radios = append(vm.Radios, o)
	return o
}
