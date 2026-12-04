"""Write the explicit, test-only controlled adapter source overlay; never run Go."""
import argparse
import json
from pathlib import Path

MAPPINGS = {
    "internal/client/adapter_memory_testexport.go": "testdata/adaptermemory/client_testexport.go",
    "export_test.go": "testdata/adaptermemory/root_export_test.go",
    "adapter_memory_test.go": "testdata/adaptermemory/root_integration_test.go",
    "adapter_subscription_memory_test.go": "testdata/adaptermemory/root_subscription_integration_test.go",
}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--output", type=Path, required=True)
    args = parser.parse_args()
    root = Path(__file__).resolve().parent.parent
    output = args.output.resolve()
    if not output.is_relative_to(Path("/tmp")):
        raise SystemExit("overlay output must be under /tmp")
    replacements = {}
    for virtual, fixture in MAPPINGS.items():
        target, backing = root / virtual, root / fixture
        if target.exists() or target.is_symlink():
            raise SystemExit(f"refusing to replace existing source: {target}")
        if not backing.is_file():
            raise SystemExit(f"missing fixture: {backing}")
        replacements[str(target)] = str(backing)
    output.parent.mkdir(parents=True, exist_ok=True)
    output.write_text(json.dumps({"Replace": replacements}, indent=2, sort_keys=True) + "\n", encoding="utf-8")
    print(output)


if __name__ == "__main__":
    main()
