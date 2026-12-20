# Facade verification

This package owns black-box verification through the public native Client and geth adapter. Check business values, generated types, classified errors, decisions, source material and lifecycle through their actual shared execution.

Public memory configuration, observation, adapter ownership and subscription memory tests belong here. Keep these tests and fixtures out of the root facade package.

For Linux process measurements, build `./internal/verification/memorybench` with `go test -c` for each revision. Pass both binaries to [admission-memory-measure.py](../../../scripts/admission-memory-measure.py) as `--baseline-binary` and `--current-binary`, and choose an output directory with `--output`. The runner uses `TestAdmissionMemory` by default. Select `--shapes fullblock-delivery --modes native` to run `TestDeliveryMemory` instead. Each sample runs in a separate process.

Use [rpcsample fixtures](../../diagnostics/rpcsample/testdata/) as test inputs, not as an alternative decoder or execution path. Keep tests that need private state in the package that owns it. See [verification and replay](../../../docs/maintenance/method-verification-pipeline.md) for what public calls and archived responses can each establish.
