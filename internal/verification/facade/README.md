# Facade verification

This package owns black-box verification through the public native Client and geth adapter. Check business values, generated types, classified errors, decisions, source material and lifecycle through their actual shared execution.

Public memory configuration, observation, adapter ownership and subscription memory tests belong here. The explicitly selected `TestMemoryMeasurement` runner shares the same adapter fixtures; `scripts/memory-budget-measure.py` builds this package and runs each selected case in a separate process. Ordinary test runs skip the measurement runner unless a case is configured. Keep these tests and fixtures out of the root facade package.

Internal rpcsample fixture access refers to this repository's shared internal/diagnostics/rpcsample directory. It is test data access, not another decoder or production execution path. Tests with real private-state requirements remain with their implementation owner; the complete ownership and evidence rules are in [the verification contract](../../../docs/design/method-verification-pipeline.md).
