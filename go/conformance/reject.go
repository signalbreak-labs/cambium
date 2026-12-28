// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

//go:build cgo

package conformance

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	backend "github.com/signalbreak-labs/cambium/go/libyangbackend"
)

// runRejectCase asserts that libyang refuses c's input and, for an oracle case
// with CAMBIUM_YANGLINT set, that yanglint refuses it too.
func runRejectCase(conformanceDir string, c Case) error {
	input, err := rejectCaseInput(conformanceDir, c)
	if err != nil {
		return err
	}
	rejection, err := libyangRejection(conformanceDir, c, input)
	if err != nil {
		return err
	}
	if rejection == nil {
		return fmt.Errorf("libyang: %s", msgAcceptedReject)
	}
	yanglint := strings.TrimSpace(os.Getenv("CAMBIUM_YANGLINT"))
	if !c.Oracle || yanglint == "" {
		return nil
	}
	format, err := parseFormat(c.InputFormat)
	if err != nil {
		return err
	}
	_, err = runYanglintOracle(yanglint, filepath.Join(conformanceDir, c.Module), filepath.Join(conformanceDir, c.Input), format, backend.WithDefaultsExplicit, "")
	switch {
	case err == nil:
		return fmt.Errorf("yanglint oracle: %s", msgAcceptedReject)
	case errors.Is(err, errYanglintFailed):
		return nil
	default:
		return err
	}
}

// runDataTreeRejectCase asserts that both libyang and datatree refuse c's
// input.
func runDataTreeRejectCase(conformanceDir string, c Case) error {
	input, err := rejectCaseInput(conformanceDir, c)
	if err != nil {
		return err
	}
	rejection, err := libyangRejection(conformanceDir, c, input)
	if err != nil {
		return fmt.Errorf("libyang: %w", err)
	}
	if rejection == nil {
		return fmt.Errorf("libyang: %s", msgAcceptedReject)
	}
	rejection, err = dataTreeRejection(conformanceDir, c, input)
	if err != nil {
		return fmt.Errorf("datatree: %w", err)
	}
	if rejection == nil {
		return fmt.Errorf("datatree: %s", msgAcceptedReject)
	}
	return nil
}

// libyangRejection parses input as a validating server does: strictly
// (unknown data is an error), then with full RFC 7950 validation of the
// datastore. It returns libyang's refusal, or nil when libyang accepts the
// document; err is a harness failure (modules, format), never a verdict.
func libyangRejection(conformanceDir string, c Case, input []byte) (rejection, err error) {
	moduleDir := filepath.Join(conformanceDir, c.Module)
	ctx, err := backend.NewContext()
	if err != nil {
		return nil, err
	}
	defer ctx.Close()
	if err := ctx.SetSearchPath(moduleDir); err != nil {
		return nil, err
	}
	if err := loadModulesInDir(ctx, moduleDir); err != nil {
		return nil, err
	}
	inFmt, err := parseFormat(c.InputFormat)
	if err != nil {
		return nil, err
	}
	tree, rejection := ctx.Parse(inFmt, backend.ParseMode{Strict: true}, input)
	if rejection != nil {
		return rejection, nil
	}
	tree.Close()
	return nil, nil
}
