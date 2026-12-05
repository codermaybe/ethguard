# Invoke each Go phase only after the coordinator grants the single compile
# token. Default Prepare performs archive/copy/input verification only, no Go.
[CmdletBinding()]
param(
    [ValidateSet('Prepare','Smoke','Bench','Heap','CPU')][string]$Phase = 'Prepare',
    [ValidateSet('block','aggregate','strict','rpcwire','wss','existing-fields','existing-block','existing-strict','receipts','receipts-route','existing-wire','wss-roundtrip')][string]$Case = 'block',
    [string]$BaselineRoot,
    [string]$Bench,
    [string]$Benchtime,
    [int]$Count = 3
)
$ErrorActionPreference = 'Stop'
$repoRoot = Split-Path $PSScriptRoot -Parent
$historicalCommit = '3853cbe06be0cdd4921b89ad4d1d9ce2b929cc4b'
$identityJson = & python (Join-Path $PSScriptRoot 'memory-budget-inputs.py') --resolve-commit $historicalCommit
if ($LASTEXITCODE -ne 0) { throw 'Historical baseline identity could not be verified.' }
$identity = ($identityJson -join [Environment]::NewLine) | ConvertFrom-Json
$commit = $identity.resolved_commit
$locationFile = Join-Path $repoRoot 'docs/tmp/memory-budget-2026-12-03-baseline-location.txt'
if (-not $BaselineRoot) {
    if (Test-Path -LiteralPath $locationFile) {
        $BaselineRoot = (Get-Content -LiteralPath $locationFile -Raw).Trim()
    } elseif ($Phase -eq 'Prepare') {
        $BaselineRoot = Join-Path $env:TEMP ('ethguard-memory-baseline-3853cbe-' + [guid]::NewGuid().ToString('N').Substring(0,8))
    } else { throw 'Run Prepare first, or supply -BaselineRoot.' }
}
$BaselineRoot = [IO.Path]::GetFullPath($BaselineRoot)
$sourceRoot = Join-Path $BaselineRoot 'source'
$archive = Join-Path $BaselineRoot 'source.zip'
$evidenceRoot = Join-Path $repoRoot 'docs/benchmarks/memory-budget-2026-12-03'
$logsRoot = Join-Path $repoRoot 'docs/tmp/memory-budget-2026-12-03'
$overlays = @(
    'internal/ethobject/block/memory_budget_bench_test.go',
    'internal/sources/transport/jsonrpc/rpcwire/memory_budget_bench_test.go',
    'internal/sources/transport/wss/adapters/native/memory_budget_bench_test.go'
)
New-Item -ItemType Directory -Force -Path $evidenceRoot,$logsRoot | Out-Null
if ($Phase -eq 'Prepare') {
    if (-not (Test-Path -LiteralPath $archive)) {
        New-Item -ItemType Directory -Force -Path $BaselineRoot | Out-Null
        & git -C $repoRoot archive --format=zip --output=$archive $commit
        if ($LASTEXITCODE -ne 0) { throw 'git archive failed' }
        Expand-Archive -LiteralPath $archive -DestinationPath $sourceRoot
    }
    foreach ($relative in $overlays) {
        Copy-Item -LiteralPath (Join-Path $repoRoot $relative) -Destination (Join-Path $sourceRoot $relative)
    }
    $BaselineRoot | Set-Content -LiteralPath $locationFile -Encoding utf8
}
& python (Join-Path $PSScriptRoot 'memory-budget-inputs.py') --baseline-root $BaselineRoot --output (Join-Path $evidenceRoot 'inputs.json')
if ($LASTEXITCODE -ne 0) { throw 'Frozen input verification failed; no Go command started.' }
if ($Phase -eq 'Prepare') { Write-Output "Prepared $sourceRoot; no Go command started."; return }

$cases = @{
    'block' = @('./internal/ethobject/block', '^BenchmarkMemoryBudgetBlockPipeline$/^bytes-5242880$/', '1x')
    'aggregate' = @('./internal/ethobject/block', '^BenchmarkMemoryBudgetAggregateFields$/^bytes-5242880$/', '1x')
    'strict' = @('./internal/ethobject/block', '^BenchmarkMemoryBudgetStrictCanonical$/^bytes-5242880$/', '1x')
    'rpcwire' = @('./internal/sources/transport/jsonrpc/rpcwire', '^BenchmarkMemoryBudgetRPCWire$/^bytes-5242880$/', '1x')
    'wss' = @('./internal/sources/transport/wss/adapters/native', '^BenchmarkMemoryBudgetWSSReceive$/^bytes-5242880$/', '1x')
    'existing-fields' = @('./internal/rpccall/adjudication', '^BenchmarkAggregateFields$', '200ms')
    'existing-block' = @('./internal/ethobject/block', '^BenchmarkBlockObject$', '200ms')
    'existing-strict' = @('./internal/rpccall/methods', '^BenchmarkStrictResolveReceipt$', '200ms')
    'receipts' = @('./internal/rpccall/methods', '^BenchmarkBlockReceiptsCanonicalValue$', '200ms')
    'receipts-route' = @('./internal/rpccall/read', '^BenchmarkBlockReceiptsCanonical(Micro|Aggregate)$', '200ms')
    'existing-wire' = @('./internal/sources/transport/jsonrpc/rpcwire', '^Benchmark(CompleteCallDelivery|DecodeResponsePublicConsumption|RequestEncoding)$', '200ms')
    'wss-roundtrip' = @('./internal/sources/transport/wss', '^BenchmarkCallRoundTrip$', '200ms')
}
$selected = $cases[$Case]
if (-not $Bench) { $Bench = $selected[1] }
if (-not $Benchtime) { $Benchtime = $selected[2] }
$stamp = Get-Date -Format 'yyyyMMdd-HHmmss-fff'
$runRoot = Join-Path $BaselineRoot "runs/$stamp-$Phase-$Case"
New-Item -ItemType Directory -Force -Path $runRoot | Out-Null
$log = Join-Path $logsRoot "$stamp-$Phase-$Case.txt"
$envNames = @('GOMAXPROCS','GOWORK','GOFLAGS','GOGC','GOMEMLIMIT','GODEBUG','MEMORY_BUDGET_HEAP_DIR')
$saved = @{}
foreach ($name in $envNames) { $saved[$name] = [Environment]::GetEnvironmentVariable($name, 'Process') }
try {
    $env:GOMAXPROCS = '2'
    $env:GOWORK = 'off'
    $env:GOFLAGS = ' '
    $env:GOGC = '100'
    $env:GOMEMLIMIT = 'off'
    $env:GODEBUG = ''
    $env:MEMORY_BUDGET_HEAP_DIR = ''
    $arguments = @('test','-p','1','-mod=readonly','-cpu=2','-parallel=1','-timeout=10m','-run=^$','-benchmem',"-bench=$Bench")
    if ($Phase -eq 'Smoke') {
        $Count = 1
        $Benchtime = '1x'
        $arguments = @('test','-p','1','-mod=readonly','-cpu=2','-parallel=1','-timeout=10m','-run=^TestMemoryBudgetBlockFixture$','-benchmem',"-bench=$Bench")
    }
    if ($Phase -eq 'Heap') {
        $Count = 1
        $Benchtime = '1x'
        $env:MEMORY_BUDGET_HEAP_DIR = $runRoot
        $arguments += @("-memprofile=$(Join-Path $runRoot 'heap.pprof')",'-memprofilerate=65536',"-o=$(Join-Path $runRoot 'bench.test.exe')")
    }
    if ($Phase -eq 'CPU') {
        $Count = 1
        $arguments += @("-cpuprofile=$(Join-Path $runRoot 'cpu.pprof')", "-o=$(Join-Path $runRoot 'bench.test.exe')")
    }
    $arguments += @("-benchtime=$Benchtime", "-count=$Count", $selected[0])
    "historical_baseline=$historicalCommit`nresolved_baseline=$commit`nresolved_tree=$($identity.resolved_tree)`nsource=$sourceRoot`nGOMAXPROCS=2 GOWORK=off GOGC=100 GOMEMLIMIT=off`ncommand=go $($arguments -join ' ')`nartifacts=$runRoot" | Set-Content -LiteralPath $log -Encoding utf8
    Push-Location $sourceRoot
    try {
        & go @arguments 2>&1 | Tee-Object -FilePath $log -Append
        if ($LASTEXITCODE -ne 0) { throw "go test failed; see $log" }
    } finally { Pop-Location }
    if ($Phase -eq 'Heap') {
        foreach ($profile in Get-ChildItem -LiteralPath $runRoot -Filter '*.pprof') {
            foreach ($index in @('alloc_space','inuse_space')) {
                & go tool pprof -top -nodecount=30 "-sample_index=$index" (Join-Path $runRoot 'bench.test.exe') $profile.FullName 2>&1 | Set-Content -LiteralPath (Join-Path $runRoot "$($profile.BaseName)-$index.txt")
                if ($LASTEXITCODE -ne 0) { throw 'pprof failed' }
            }
        }
    }
    if ($Phase -eq 'CPU') {
        & go tool pprof -top -nodecount=30 (Join-Path $runRoot 'bench.test.exe') (Join-Path $runRoot 'cpu.pprof') 2>&1 | Set-Content -LiteralPath (Join-Path $runRoot 'cpu-top.txt')
        if ($LASTEXITCODE -ne 0) { throw 'CPU pprof failed' }
    }
} finally {
    foreach ($name in $envNames) { [Environment]::SetEnvironmentVariable($name, $saved[$name], 'Process') }
}
& python (Join-Path $PSScriptRoot 'memory-budget-inputs.py') --baseline-root $BaselineRoot --output (Join-Path $evidenceRoot 'inputs.json')
if ($LASTEXITCODE -ne 0) { throw 'Post-run input verification failed; discard run.' }
Write-Output "Log: $log; artifacts: $runRoot"

