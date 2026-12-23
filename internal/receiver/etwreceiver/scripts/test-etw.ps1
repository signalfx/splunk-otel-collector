# Copyright Splunk, Inc.
# Copyright The OpenTelemetry Authors
# SPDX-License-Identifier: Apache-2.0

[CmdletBinding()]
param(
    [ValidateSet('host', 'containers', 'containers-tracelogging')]
    [string] $Case = 'host',
    [string] $CollectorExe,
    [string] $ContainerImage = 'mcr.microsoft.com/windows/nanoserver:ltsc2025@sha256:5c42e42b31816a3a7619cb71b4f14353793a47293e198dbde8fe4fce2c8935cb'
)

$ErrorActionPreference = 'Stop'
if (-not $IsWindows) { throw 'ETW smoke tests require Windows.' }
$identity = [Security.Principal.WindowsIdentity]::GetCurrent()
try {
    $principal = [Security.Principal.WindowsPrincipal]::new($identity)
    $performanceLogUsers = [Security.Principal.SecurityIdentifier]::new('S-1-5-32-559')
    if (-not ($principal.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator) -or
            $principal.IsInRole($performanceLogUsers))) {
        throw 'Run this smoke test as a Windows administrator or a Performance Log Users account.'
    }
} finally {
    $identity.Dispose()
}
$moduleRoot = (Resolve-Path (Join-Path $PSScriptRoot '..')).Path
if (-not $CollectorExe) {
    $repoRoot = (Resolve-Path (Join-Path $moduleRoot '../../..')).Path
    $arch = if ([Runtime.InteropServices.RuntimeInformation]::OSArchitecture -eq 'Arm64') { 'arm64' } else { 'amd64' }
    $CollectorExe = Join-Path $repoRoot "bin/otelcol_windows_${arch}.exe"
}
$CollectorExe = (Resolve-Path -LiteralPath $CollectorExe).Path
$usesContainer = $Case -ne 'host'
$checkDns = $Case -eq 'containers'
$emitterCase = if ($usesContainer) { 'containers' } else { 'host' }

function Start-TestProcess([string] $File, [string[]] $Arguments) {
    $start = [Diagnostics.ProcessStartInfo]::new($File)
    $start.WorkingDirectory = $moduleRoot
    $start.UseShellExecute = $false
    $start.CreateNoWindow = $true
    $start.RedirectStandardOutput = $true
    $start.RedirectStandardError = $true
    $start.Environment['NO_WINDOWS_SERVICE'] = '1'
    foreach ($argument in $Arguments) {
        $start.ArgumentList.Add($argument)
    }
    $process = [Diagnostics.Process]::Start($start)
    [pscustomobject]@{
        Process = $process
        Stdout = $process.StandardOutput.ReadToEndAsync()
        Stderr = $process.StandardError.ReadToEndAsync()
    }
}

function Stop-TestProcess($Running) {
    try {
        if (-not $Running.Process.HasExited) {
            $Running.Process.Kill($true)
            if (-not $Running.Process.WaitForExit(5000)) {
                throw "Process $($Running.Process.Id) did not exit after termination."
            }
        }
    } finally {
        $Running.Process.Dispose()
    }
}

function Invoke-TestProcess([string] $File, [string[]] $Arguments, [int] $TimeoutMs = 30000, [switch] $AllowFailure) {
    $running = Start-TestProcess $File $Arguments
    try {
        if (-not $running.Process.WaitForExit($TimeoutMs) -or
            -not $running.Stdout.Wait(5000) -or -not $running.Stderr.Wait(5000)) {
            throw "$File timed out."
        }
        if ($running.Process.ExitCode -ne 0 -and -not $AllowFailure) {
            throw "$File exited with $($running.Process.ExitCode): $($running.Stderr.Result)"
        }
        $running.Stdout.Result.Trim()
    } finally {
        Stop-TestProcess $running
    }
}

function Read-ExportedLogs([string] $Path) {
    if (-not (Test-Path -LiteralPath $Path)) { return }
    $file = [IO.File]::Open($Path, [IO.FileMode]::Open, [IO.FileAccess]::Read, [IO.FileShare]::ReadWrite)
    $reader = [IO.StreamReader]::new($file)
    try {
        while ($null -ne ($line = $reader.ReadLine())) {
            if (-not $line) { continue }
            try {
                $export = $line | ConvertFrom-Json -AsHashtable
            } catch {
                if ($reader.EndOfStream) { return } # The exporter may still be writing the last line.
                throw
            }
            foreach ($resource in $export.resourceLogs) {
                foreach ($scope in $resource.scopeLogs) {
                    foreach ($record in $scope.logRecords) {
                        $attributes = @{}
                        foreach ($attribute in $record.attributes) {
                            $attributes[$attribute.key] = ($attribute.value.Values | Select-Object -First 1)
                        }
                        [pscustomobject]@{ Record = $record; Attr = $attributes }
                    }
                }
            }
        }
    } finally {
        $reader.Dispose()
    }
}

function Assert-HostRecords($Records, $Variants, [int] $EmitterPID) {
    foreach ($variant in $Variants) {
        $events = @($Records | Where-Object { $_.Record.eventName -eq $variant.event })
        if ($events.Count -ne 1) { throw "Expected one $($variant.event), got $($events.Count)." }
        $event = $events[0]
        if ($event.Attr['etw.provider.id'] -ne $variant.guid -or
            $event.Attr['etw.provider.name'] -cne $variant.provider -or
            [int] $event.Attr['etw.process.id'] -ne $EmitterPID -or
            -not $event.Attr.ContainsKey('etw.thread.id') -or
            -not $event.Attr.ContainsKey('etw.event.id') -or [int] $event.Attr['etw.event.id'] -ne 0 -or
            $event.Attr.ContainsKey('etw.container.id') -or
            [int] $event.Record.severityNumber -ne 9 -or $event.Record.severityText -ne 'INFO' -or
            $event.Record.body.Count -or $event.Record.traceId -or $event.Record.spanId) {
            throw "Unexpected header for $($variant.event): $($event.Record | ConvertTo-Json -Depth 10 -Compress)"
        }
        if ([long] $event.Record.timeUnixNano -le 0 -or
            [long] $event.Record.observedTimeUnixNano -lt [long] $event.Record.timeUnixNano) {
            throw "Invalid timestamps for $($variant.event)."
        }
        if ([long] $event.Attr.MyAnswer -ne 42 -or [long] $event.Attr.MyBigCount -ne 1000000000001 -or
            [long] $event.Attr.MyDelta -ne -7 -or [Math]::Abs([double] $event.Attr.MyPi - [Math]::PI) -gt 1e-12 -or
            $event.Attr.MyMessage -cne 'hello-from-test' -or $event.Attr.MyWideMessage -cne 'wide☃' -or
            [long] $event.Attr.MyFiletime -ne 1704067200000000000 -or
            [long] $event.Attr['MyNested.NestedAnswer'] -ne 99 -or
            $event.Attr['MyNested.NestedMessage'] -cne 'nested-from-dynamic') {
            throw "Unexpected payload for $($variant.event): $($event.Attr | ConvertTo-Json -Compress)"
        }
    }
}

function Assert-ContainerRecords($Records, [int] $EmitterPID, [string] $DNSProbe, [bool] $CheckDns) {
    $hostRecords = @($Records | Where-Object { $_.Attr.origin -eq 'host' })
    $containerRecords = @($Records | Where-Object { $_.Attr.origin -eq 'container' })
    $dns = @($Records | Where-Object { $_.Attr.QueryName -ieq $DNSProbe })
    if ($hostRecords.Count -ne 6 -or $containerRecords.Count -ne 6) {
        throw 'Expected six TraceLogging records per origin.'
    }
    if ($Records | Where-Object {
        $_.Record.eventName -eq 'SiloDynamicVerboseEvent' -or
            ($_.Record.eventName -eq 'SiloControlEvent' -and $_.Attr.origin -ne 'host')
    }) {
        throw 'A filtered verbose or container control record was exported.'
    }
    $containerID = $containerRecords[0].Attr['etw.container.id']
    if ($containerID -cnotmatch '^[\x20-\x7e]{1,256}$' -or
        ($containerRecords + $dns | Where-Object { $_.Attr['etw.container.id'] -cne $containerID }) -or
        ($hostRecords | Where-Object { $_.Attr.ContainsKey('etw.container.id') -or [int] $_.Attr['etw.process.id'] -ne $EmitterPID })) {
        throw 'Container attribution did not distinguish host records and the one container.'
    }
    foreach ($origin in 'host', 'container') {
        $eventNames = if ($origin -eq 'host') { 'SiloDynamicEvent', 'SiloControlEvent' } else { 'SiloStaticEvent', 'SiloDynamicEvent' }
        foreach ($eventName in $eventNames) {
            $matches = @($Records | Where-Object { $_.Attr.origin -eq $origin -and $_.Record.eventName -eq $eventName })
            $sequence = @($matches | ForEach-Object { [int] $_.Attr.seq } | Sort-Object)
            if ($matches.Count -ne 3 -or ($sequence -join ',') -ne '0,1,2' -or
                ($matches | Where-Object { [int] $_.Record.severityNumber -ne 9 })) {
                throw "Expected INFO sequence 0,1,2 for $eventName from $origin."
            }
        }
    }
    if ($CheckDns -and ($dns.Count -lt 1 -or ($dns | Where-Object { [int] $_.Attr['etw.event.id'] -ne 3006 }))) {
        throw "Expected only DNS event 3006 for $DNSProbe."
    }
}

$runID = [guid]::NewGuid().ToString('N').Substring(0, 16)
$sessionName = "OtelCollectorETW-Test-$runID"
$runDirectory = Join-Path ([IO.Path]::GetTempPath()) "otel-etw-test-$runID"
$containerName = "otel-etw-test-$runID"
$emitter = Join-Path $runDirectory 'testprovider.exe'
$configPath = Join-Path $runDirectory 'collector.yaml'
$outputPath = Join-Path $runDirectory 'records.json'
$dnsProbe = "otap-etw-silo-$runID.invalid"
$collector = $null
$runContainer = $false
$previousGoToolchain = $env:GOTOOLCHAIN
$previousCGO = $env:CGO_ENABLED
New-Item -ItemType Directory -Path $runDirectory | Out-Null
try {
    $env:GOTOOLCHAIN = 'go1.26.12'
    $env:CGO_ENABLED = '0'
    $providerSource = Join-Path $moduleRoot 'testdata/testprovider'
    $null = Invoke-TestProcess 'go' @('-C', $providerSource, 'build', '-mod=readonly', '-o', $emitter, '.') -TimeoutMs 120000
    $variants = Invoke-TestProcess $emitter @('-case', $emitterCase, '-run-id', $runID, '-describe') | ConvertFrom-Json
    $providers = @()
    if (-not $usesContainer) {
        $providers += @{ name = $variants[0].provider.ToLowerInvariant(); kind = 'tracelogging'; level = 'verbose'; keywords = 1; enable_in_containers = $true }
        $providers += @{ guid = $variants[1].guid; level = 'verbose'; keywords = 1 }
        $providers += @{ guid = $variants[2].guid; level = 'verbose'; keywords = 1; enable_in_containers = $true }
    } else {
        $serverOS = Invoke-TestProcess 'docker' @('version', '--format', '{{.Server.Os}}') -TimeoutMs 10000
        if ($serverOS -ne 'windows') { throw 'The container case requires a Windows Docker engine.' }
        $imageId = Invoke-TestProcess 'docker' @('image', 'inspect', '--format', '{{.Id}}', $ContainerImage) -TimeoutMs 10000 -AllowFailure
        if (-not $imageId) { $null = Invoke-TestProcess 'docker' @('pull', $ContainerImage) -TimeoutMs 180000 }
        for ($i = 0; $i -lt $variants.Count; $i++) {
            $providers += @{ name = $variants[$i].provider; kind = 'tracelogging'; level = 'information'; keywords = 1; enable_in_containers = ($i -ne 2) }
        }
        if ($checkDns) {
            $providers += @{ name = 'Microsoft-Windows-DNS-Client'; kind = 'manifest'; event_ids = @(3006); enable_in_containers = $true }
        }
    }
    @{
        receivers = @{ 'etw/smoke' = @{ session_name = $sessionName; session = @{ on_conflict = 'fail' }; providers = $providers } }
        exporters = @{ file = @{ path = $outputPath; flush_interval = '100ms' } }
        service = @{ telemetry = @{ metrics = @{ level = 'none' } }; pipelines = @{ logs = @{ receivers = @('etw/smoke'); exporters = @('file') } } }
    } | ConvertTo-Json -Depth 10 | Set-Content -LiteralPath $configPath -Encoding utf8
    $null = Invoke-TestProcess $CollectorExe @('validate', "--config=$configPath")
    $queryOutput = Invoke-TestProcess 'logman.exe' @('query', $sessionName, '-ets') -AllowFailure
    if ($queryOutput -match [regex]::Escape($sessionName)) { throw "A logger named $sessionName already exists." }
    $collector = Start-TestProcess $CollectorExe @("--config=$configPath")
    $emitterPID = [int] (Invoke-TestProcess $emitter @('-case', $emitterCase, '-run-id', $runID))
    if ($usesContainer) {
        $runContainer = $true
        $mount = "type=bind,src=$runDirectory,dst=C:\fixture,readonly"
        $null = Invoke-TestProcess 'docker' @('run', '--rm', '--pull=never', '--name', $containerName, '--isolation=process', '--network=none', '--mount', $mount, $ContainerImage, 'C:\fixture\testprovider.exe', '-case', $emitterCase, '-origin', 'container', '-run-id', $runID) -TimeoutMs 60000
    }
    $watch = [Diagnostics.Stopwatch]::StartNew()
    $expectedRecords = if ($checkDns) { 13 } elseif ($usesContainer) { 12 } else { 3 }
    do {
        if ($collector.Process.HasExited) { throw "Collector exited: $($collector.Stderr.Result)" }
        $records = @(Read-ExportedLogs $outputPath | Where-Object { $_.Attr.run_id -eq $runID -or ($checkDns -and $_.Attr.QueryName -ieq $dnsProbe) })
        $ready = $records.Count -ge $expectedRecords -and (-not $checkDns -or ($records | Where-Object { $_.Attr.QueryName -ieq $dnsProbe }))
        if (-not $ready) { Start-Sleep -Milliseconds 100 }
    } until ($ready -or $watch.ElapsedMilliseconds -gt 20000)
    if (-not $ready) { throw "Missing smoke records after $($watch.ElapsedMilliseconds)ms. Received $($records.Count)." }
    if (-not $usesContainer) {
        Assert-HostRecords $records $variants $emitterPID
    } else {
        Start-Sleep -Milliseconds 1500 # Allow the final ETW buffer for negative assertions.
        $records = @(Read-ExportedLogs $outputPath | Where-Object { $_.Attr.run_id -eq $runID -or ($checkDns -and $_.Attr.QueryName -ieq $dnsProbe) })
        Assert-ContainerRecords $records $emitterPID $dnsProbe $checkDns
    }
    Write-Output "ETW $Case smoke test passed."
} finally {
    $env:GOTOOLCHAIN = $previousGoToolchain
    $env:CGO_ENABLED = $previousCGO
    try {
        if ($runContainer) { $null = Invoke-TestProcess 'docker' @('rm', '-f', $containerName) -AllowFailure }
    } finally {
        try {
            if ($collector) {
                try {
                    # The unique fixture name was available before starting this process.
                    $null = Invoke-TestProcess 'logman.exe' @('stop', $sessionName, '-ets') -AllowFailure
                } finally {
                    Stop-TestProcess $collector
                    if ($collector.Stderr.IsCompletedSuccessfully) { Write-Verbose $collector.Stderr.Result }
                }
            }
        } finally {
            $resolvedRun = (Resolve-Path -LiteralPath $runDirectory).Path
            $tempRoot = (Resolve-Path -LiteralPath ([IO.Path]::GetTempPath())).Path.TrimEnd([char] '\')
            if ((Split-Path -Parent $resolvedRun) -eq $tempRoot -and (Split-Path -Leaf $resolvedRun) -eq "otel-etw-test-$runID") {
                Remove-Item -LiteralPath $resolvedRun -Recurse -Force
            }
        }
    }
}
