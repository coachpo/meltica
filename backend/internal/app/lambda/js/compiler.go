package js

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/dop251/goja"
	"github.com/dop251/goja/parser"

	"github.com/coachpo/meltica/internal/app/lambda/strategies"
	"github.com/coachpo/meltica/internal/domain/marketplace"
	"github.com/coachpo/meltica/internal/domain/schema"
)

// InitializationTimeout bounds code run while the catalog or lifecycle is
// being changed. Execution after startup follows the instance context.
const InitializationTimeout = 5 * time.Second

func compileModule(ctx context.Context, fullPath string, source []byte) (*Module, error) {
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("compile strategy: %w", err)
	}
	program, err := compileScript(fullPath, source)
	if err != nil {
		return nil, err
	}
	meta, err := extractMetadata(ctx, program)
	if err != nil {
		return nil, fmt.Errorf("strategy loader: %s: %w", fullPath, err)
	}
	module := &Module{
		Origin: marketplace.Local(), Contract: marketplace.Contract,
		Name:     meta.Name,
		Filename: filepath.Base(fullPath),
		Path:     fullPath,
		Hash:     sourceHash(source),
		Tag:      meta.Tag,
		Tags:     nil,
		Metadata: meta,
		Program:  program,
		Size:     int64(len(source)),
	}
	return module, nil
}

func compileScript(fullPath string, source []byte) (*goja.Program, error) {
	// Strategy source is self-contained. Never read an external source map
	// during an upload, startup or replay.
	tree, err := goja.Parse(fullPath, string(source), parser.WithDisableSourceMaps)
	var program *goja.Program
	if err == nil {
		program, err = goja.CompileAST(tree, true)
	}
	if err != nil {
		diagErr := NewDiagnosticError(
			fmt.Sprintf("compile module %q failed", filepath.Base(fullPath)),
			err,
			compileDiagnostic(err),
		)
		return nil, fmt.Errorf("strategy loader: compile %q: %w", fullPath, diagErr)
	}

	return program, nil
}

func extractMetadata(ctx context.Context, program *goja.Program) (strategies.Metadata, error) {
	rt := goja.New()
	// Catalog defaults cannot depend on the date of the most recent refresh.
	rt.SetTimeSource(func() time.Time { return time.UnixMilli(0).UTC() })
	rt.SetRandSource(randomStream(0))
	ctx, cancel := context.WithTimeout(ctx, InitializationTimeout)
	defer cancel()
	stop := context.AfterFunc(ctx, func() { rt.Interrupt(ctx.Err()) })
	defer stop()
	var meta strategies.Metadata
	var err error
	if exception := rt.Try(func() { meta, err = readMetadata(rt, program) }); exception != nil {
		return strategies.Metadata{}, NewDiagnosticError("metadata access failed", exception, executeDiagnostic(exception))
	}
	return meta, err
}

func readMetadata(rt *goja.Runtime, program *goja.Program) (strategies.Metadata, error) {
	exports, err := runModule(rt, program)
	if err != nil {
		return strategies.Metadata{}, err
	}
	raw := exports.Get("metadata")
	if raw == nil || goja.IsUndefined(raw) || goja.IsNull(raw) {
		diagErr := NewDiagnosticError(
			"metadata export missing",
			errors.New("metadata export missing"),
			Diagnostic{
				Stage:   DiagnosticStageValidation,
				Message: "metadata export missing",
				Line:    0,
				Column:  0,
				Hint:    "Expose module.exports.metadata with required fields.",
			},
		)
		return strategies.Metadata{}, diagErr
	}

	var meta strategies.Metadata
	if err := rt.ExportTo(raw, &meta); err != nil {
		diagErr := NewDiagnosticError(
			"metadata export invalid",
			err,
			Diagnostic{
				Stage:   DiagnosticStageValidation,
				Message: diagnosticMessage(err),
				Line:    0,
				Column:  0,
				Hint:    "Ensure metadata export matches the strategies.Metadata schema.",
			},
		)
		return strategies.Metadata{}, diagErr
	}

	normalizeMetadata(&meta)

	issues := strategies.ValidateMetadata(meta)
	if len(issues) > 0 {
		diagnostics := validationDiagnosticsFromIssues(issues)
		diagErr := NewDiagnosticError("metadata validation failed", nil, diagnostics...)
		return strategies.Metadata{}, diagErr
	}

	if _, ok := goja.AssertFunction(exports.Get("create")); !ok {
		return strategies.Metadata{}, validationError("create", "create(env) must be a function")
	}
	meta.Config = strategies.WithDryRunField(meta.Config)

	return strategies.CloneMetadata(meta), nil
}

func normalizeMetadata(meta *strategies.Metadata) {
	if meta == nil {
		return
	}
	// Identity whitespace is an error, not permission to move a similar alias.
	meta.Name = strings.ToLower(meta.Name)
	meta.DisplayName = strings.TrimSpace(meta.DisplayName)
	meta.Description = strings.TrimSpace(meta.Description)

	for idx := range meta.Config {
		field := meta.Config[idx]
		field.Name = strings.TrimSpace(field.Name)
		field.Type = strings.TrimSpace(field.Type)
		field.Description = strings.TrimSpace(field.Description)
		meta.Config[idx] = field
	}

	writeIdx := 0
	for _, evt := range meta.Events {
		trimmed := schema.EventType(strings.TrimSpace(string(evt)))
		if trimmed == "" {
			continue
		}
		meta.Events[writeIdx] = trimmed
		writeIdx++
	}
	if writeIdx == 0 {
		meta.Events = nil
	} else {
		meta.Events = meta.Events[:writeIdx]
	}
}

func runModule(rt *goja.Runtime, program *goja.Program) (*goja.Object, error) {
	rt.SetParserOptions(parser.WithDisableSourceMaps)
	rt.SetFieldNameMapper(goja.TagFieldNameMapper("json", true))
	module := rt.NewObject()
	exports := rt.NewObject()
	if err := module.Set("exports", exports); err != nil {
		return nil, fmt.Errorf("module init: %w", err)
	}
	if err := rt.Set("exports", exports); err != nil {
		return nil, fmt.Errorf("module init: %w", err)
	}
	if err := rt.Set("module", module); err != nil {
		return nil, fmt.Errorf("module init: %w", err)
	}

	if err := rt.Set("console", buildConsole(rt)); err != nil {
		return nil, fmt.Errorf("module init: %w", err)
	}

	if _, err := rt.RunProgram(program); err != nil {
		diagErr := NewDiagnosticError(
			"execute module failed",
			err,
			executeDiagnostic(err),
		)
		return nil, fmt.Errorf("strategy loader: execute module: %w", diagErr)
	}

	value := module.Get("exports")
	object, ok := value.(*goja.Object)
	if !ok {
		return nil, validationError("module.exports", "module exports must be an object")
	}
	return object, nil
}

func buildConsole(rt *goja.Runtime) *goja.Object {
	console := rt.NewObject()
	noop := func(goja.FunctionCall) goja.Value { return goja.Undefined() }
	_ = console.Set("log", noop)
	_ = console.Set("error", noop)
	_ = console.Set("warn", noop)
	_ = console.Set("info", noop)
	return console
}

func validationError(path, message string) error {
	issues := []strategies.MetadataIssue{{Path: path, Message: message}}
	return NewDiagnosticError("metadata validation failed", nil, validationDiagnosticsFromIssues(issues)...)
}
