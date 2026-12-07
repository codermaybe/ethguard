package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"

	"github.com/codermaybe/ethguard/internal/rpcschema"
)

func main() {
	out := flag.String("out", "types.gen.go", "output Go file")
	auditOut := flag.String("audit-out", "", "deterministic generation audit output")
	responseOut := flag.String("response-out", "", "output directory for shared response readers and traversal")
	typedResponseOut := flag.String("typed-response-out", "", "output directory for internal checked-view typed construction")
	manifestPath := flag.String("manifest", "internal/rpcschema/manifest.json", "build-time generation contract")
	sourceDir := flag.String("source-dir", "", "candidate spec directory; empty uses embedded source")
	flag.Parse()
	manifest, err := rpcschema.LoadManifest(*manifestPath)
	if err != nil {
		fail("%v", err)
	}
	var bundle rpcschema.Bundle
	if *sourceDir == "" {
		bundle, err = rpcschema.Read()
	} else {
		bundle, err = rpcschema.ReadFrom(os.DirFS(*sourceDir))
	}
	if err != nil {
		fail("%v", err)
	}
	reg, roots, err := compileBundle(bundle, manifest)
	if err != nil {
		fail("%v", err)
	}
	staging, err := os.MkdirTemp("", "ethguard-rpcschema-gen-")
	if err != nil {
		fail("%v", err)
	}
	defer func() { _ = os.RemoveAll(staging) }()
	generated := filepath.Join(staging, "types.gen.go")
	if err = emit(reg, bundle.Version, roots, generated); err != nil {
		fail("%v", err)
	}
	readers, results := filepath.Join(staging, "readers.gen.go"), filepath.Join(staging, "results.gen.go")
	if err = emitResponse(reg, bundle.Version, roots, readers, results); err != nil {
		fail("%v", err)
	}
	typedDirectory := filepath.Join(staging, "typedresponse")
	if err = os.MkdirAll(typedDirectory, 0755); err != nil {
		fail("%v", err)
	}
	typedBlock := filepath.Join(typedDirectory, "block.gen.go")
	if err = emitTypedResponseBridge(compileResponsePlan(reg, roots), bundle.Version, typedBlock); err != nil {
		fail("%v", err)
	}
	audit := filepath.Join(staging, "types.audit.json")
	// Audit validation always runs, even when no audit output was requested.
	if err = writeGenerationAudit(bundle, reg, roots, generated, audit, readers, results, typedBlock); err != nil {
		fail("%v", err)
	}
	files := map[string]string{*out: generated}
	if *responseOut != "" {
		if err = os.MkdirAll(*responseOut, 0755); err != nil {
			fail("%v", err)
		}
		if err = addGeneratedOutput(files, filepath.Join(*responseOut, "readers.gen.go"), readers); err != nil {
			fail("%v", err)
		}
		if err = addGeneratedOutput(files, filepath.Join(*responseOut, "results.gen.go"), results); err != nil {
			fail("%v", err)
		}
	}
	if *typedResponseOut != "" {
		if err = os.MkdirAll(*typedResponseOut, 0755); err != nil {
			fail("%v", err)
		}
		if err = addGeneratedOutput(files, filepath.Join(*typedResponseOut, "block.gen.go"), typedBlock); err != nil {
			fail("%v", err)
		}
	}
	if *auditOut != "" {
		if err = addGeneratedOutput(files, *auditOut, audit); err != nil {
			fail("%v", err)
		}
	}
	if err = publishGenerated(files); err != nil {
		fail("%v", err)
	}
	fmt.Fprintf(os.Stderr, "gen: wrote %s (%d objects, %d fields, %d unions, %d shims)\n", *out, reg.report.objects, reg.report.countFields, len(reg.unionList), reg.report.countShims)
}

func compileBundle(bundle rpcschema.Bundle, manifest rpcschema.Manifest) (*registry, map[string]*ref, error) {
	if err := manifest.Validate(); err != nil {
		return nil, nil, err
	}
	if err := validateSourceSelection(bundle, manifest); err != nil {
		return nil, nil, err
	}
	if _, err := reviewedScalarPolicies(manifest); err != nil {
		return nil, nil, err
	}
	if err := rpcschema.ValidateSelectedData(bundle, manifest.Selections()); err != nil {
		return nil, nil, err
	}
	reg := newRegistry(manifest, &genReport{visited: map[string]bool{}})
	for _, applied := range bundle.Errata {
		reg.report.errata = append(reg.report.errata, applied.ID+" SHA-256 "+applied.SHA256)
	}
	names := append([]string{}, manifest.ResultMethods...)
	sort.Strings(names)
	if len(names) != len(bundle.Results) {
		return nil, nil, fmt.Errorf("spec: Manifest result selection and source inventory differ")
	}
	for _, name := range names {
		raw, err := rpcschema.SelectSchema(bundle, rpcschema.SchemaSelection{Source: rpcschema.SchemaRef{Method: name, Part: "result"}})
		if err != nil {
			return nil, nil, err
		}
		node, err := parseSchema(raw)
		if err != nil {
			return nil, nil, err
		}
		if err = reg.registerModelNames(node, name+".result"); err != nil {
			return nil, nil, err
		}
	}
	roots := make(map[string]*ref, len(names))
	for _, name := range names {
		node, err := parseSchema(bundle.Results[name])
		if err != nil {
			return nil, nil, err
		}
		root, err := reg.walk(node, name+".result")
		if err != nil {
			return nil, nil, err
		}
		roots[name] = root
		reg.report.methods = append(reg.report.methods, name)
	}
	if err := generateRequestRoots(reg, bundle.Requests); err != nil {
		return nil, nil, err
	}
	if err := reg.validatePolicyUsage(); err != nil {
		return nil, nil, err
	}
	if err := reg.validatePublicNames(roots); err != nil {
		return nil, nil, err
	}
	if _, err := reg.valueValidationObjects(roots); err != nil {
		return nil, nil, err
	}
	plan := compileResponsePlan(reg, roots)
	for _, method := range responseMethodNames(plan) {
		for _, bound := range plan.prefixBounds(plan.roots[method], prefixBound{}) {
			if bound.bytes < 0 {
				return nil, nil, fmt.Errorf("spec: %s.result: dynamic result keys require an explicit official-prefix resource bound", method)
			}
		}
	}
	return reg, roots, nil
}

func addGeneratedOutput(files map[string]string, path, staged string) error {
	for existing := range files {
		same, err := sameOutputFile(path, existing)
		if err != nil {
			return err
		}
		if same {
			return fmt.Errorf("generated output targets must differ: %s and %s", existing, path)
		}
	}
	files[path] = staged
	return nil
}

// Prepare every output before replacing any. On publication failure restore
// prior bytes so failed generation does not leave mixed generated versions.
func publishGenerated(files map[string]string) error {
	paths := make([]string, 0, len(files))
	for path := range files {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	staged := map[string]string{}
	old := map[string][]byte{}
	existed := map[string]bool{}
	defer func() {
		for _, path := range staged {
			_ = os.Remove(path)
		}
	}()
	for _, path := range paths {
		before, err := os.ReadFile(path)
		if err == nil {
			old[path] = before
			existed[path] = true
		} else if !os.IsNotExist(err) {
			return err
		}
		raw, err := os.ReadFile(files[path])
		if err != nil {
			return err
		}
		f, err := os.CreateTemp(filepath.Dir(path), ".rpcschema-gen-*")
		if err != nil {
			return err
		}
		staged[path] = f.Name()
		if _, err = f.Write(raw); err != nil {
			_ = f.Close()
			return err
		}
		if err = f.Chmod(0644); err != nil {
			_ = f.Close()
			return err
		}
		if err = f.Close(); err != nil {
			return err
		}
	}
	for i, path := range paths {
		if err := os.Rename(staged[path], path); err != nil {
			for _, done := range paths[:i] {
				if existed[done] {
					if rollbackErr := os.WriteFile(done, old[done], 0644); rollbackErr != nil {
						return fmt.Errorf("publish: %v; restore %s: %w", err, done, rollbackErr)
					}
				} else {
					if rollbackErr := os.Remove(done); rollbackErr != nil {
						return fmt.Errorf("publish: %v; remove %s: %w", err, done, rollbackErr)
					}
				}
			}
			return err
		}
	}
	return nil
}
func fail(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "gen: "+format+"\n", args...)
	os.Exit(1)
}

func sameOutputFile(a, b string) (bool, error) {
	left, err := filepath.Abs(a)
	if err != nil {
		return false, err
	}
	right, err := filepath.Abs(b)
	if err != nil {
		return false, err
	}
	if left == right {
		return true, nil
	}
	leftInfo, leftErr := os.Stat(left)
	rightInfo, rightErr := os.Stat(right)
	if leftErr == nil && rightErr == nil && os.SameFile(leftInfo, rightInfo) {
		return true, nil
	}
	// Resolve directory symlinks even when the final file does not exist yet.
	leftDir, err := filepath.EvalSymlinks(filepath.Dir(left))
	if err != nil {
		return false, err
	}
	rightDir, err := filepath.EvalSymlinks(filepath.Dir(right))
	if err != nil {
		return false, err
	}
	return filepath.Join(leftDir, filepath.Base(left)) == filepath.Join(rightDir, filepath.Base(right)), nil
}
