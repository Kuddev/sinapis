# Windows host counters for a single FastQVM process and live SinapisBench reports.
[CmdletBinding()]
param(
    [Parameter(Mandatory)][int]$EnginePid,
    [Parameter(Mandatory)][string[]]$Report,
    [Parameter(Mandatory)][string]$OutFile,
    [ValidateRange(2,3600)][int]$Seconds = 900
)

$ErrorActionPreference = 'Stop'
$utf8 = [Text.UTF8Encoding]::new($false)
[Console]::OutputEncoding = $utf8
$engine = Get-Process -Id $EnginePid
if ($engine.ProcessName -ne 'fastqvm') { throw 'Expected a running fastqvm.exe' }
$paths = $Report | ForEach-Object { $ExecutionContext.SessionState.Path.GetUnresolvedProviderPathFromPSPath($_) }

function Get-BenchScene {
    foreach ($path in $paths) {
        if (![IO.File]::Exists($path)) { continue }
        # 首次读取到新场景时，上一采样区间仍可能含有预热或上一场景的负载。
        # 允许采集脚本在读取期间原子替换报告。当前句柄继续读取原来的完整版本。
        $stream = [IO.File]::Open($path, 'Open', 'Read', [IO.FileShare]::ReadWrite -bor [IO.FileShare]::Delete)
        $reader = [IO.StreamReader]::new($stream, $utf8)
        try { $data = $reader.ReadToEnd() | ConvertFrom-Json } finally { $reader.Dispose() }
        if ($data.schema -eq 1 -and $data.run_id -and !$data.complete -and $data.measuring -and $data.active) {
            return @{run_id=$data.run_id; scene=$data.active; stamp=$data.updated_unix_ms}
        }
    }
}

$counters = @(
    "\GPU Engine(pid_${EnginePid}_*)\Utilization Percentage"
    "\GPU Process Memory(pid_${EnginePid}_*)\Dedicated Usage"
    "\GPU Process Memory(pid_${EnginePid}_*)\Shared Usage"
)
$dest = $ExecutionContext.SessionState.Path.GetUnresolvedProviderPathFromPSPath($OutFile)
$file = [IO.File]::Open($dest, 'CreateNew', 'Write', 'Read')
$writer = [IO.StreamWriter]::new($file, $utf8)
$writer.AutoFlush = $true
$clock = [Diagnostics.Stopwatch]::StartNew()
$previous = $null
try {
    Get-Counter -Counter $counters -SampleInterval 1 -MaxSamples ($Seconds + 1) | ForEach-Object {
        $engine.Refresh()
        if ($engine.HasExited) { throw 'FastQVM exited' }
        $now = $clock.Elapsed.TotalMilliseconds
        $cpu = $engine.TotalProcessorTime.TotalMilliseconds
        $phase = Get-BenchScene
        $row = [ordered]@{
            unix_ms = [DateTimeOffset]::Now.ToUnixTimeMilliseconds()
            pid = $EnginePid
            run_id = $null
            scene = $null
            rss_mib = [math]::Round($engine.WorkingSet64 / 1MB, 2)
            private_mib = [math]::Round($engine.PrivateMemorySize64 / 1MB, 2)
            gpu = @{}
        }
        foreach ($sample in $_.CounterSamples) {
            if ($sample.Status -notin 0,1) { continue }
            $instance = [regex]::Match($sample.InstanceName.ToLowerInvariant(), '^pid_\d+_luid_(.+_phys_\d+)(?:_eng_\d+_engtype_(.+))?$')
            if (!$instance.Success) { continue }
            $adapter = $instance.Groups[1].Value
            $kind = $instance.Groups[2].Value
            if (!$row.gpu.ContainsKey($adapter)) { $row.gpu[$adapter] = @{} }
            $gpu = $row.gpu[$adapter]
            if ($kind) {
                # 同类队列可以并行，不能把利用率相加，也不能把缺少的计数器填成零。
                $key = ($kind -replace ' \d+$','') + '_pct'
                $gpu[$key] = [math]::Round([math]::Max([double]$gpu[$key], $sample.CookedValue), 3)
            } elseif ($sample.Path.EndsWith('\Dedicated Usage', [StringComparison]::OrdinalIgnoreCase)) {
                $gpu['dedicated_mib'] = [math]::Round($sample.CookedValue / 1MB, 2)
            } elseif ($sample.Path.EndsWith('\Shared Usage', [StringComparison]::OrdinalIgnoreCase)) {
                $gpu['shared_mib'] = [math]::Round($sample.CookedValue / 1MB, 2)
            }
        }
        if ($previous) {
            $row.interval_ms = [math]::Round($now - $previous.time, 2)
            $row.cpu_pct = [math]::Round(100 * ($cpu - $previous.cpu) / ($now - $previous.time), 2)
            if ($phase -and $previous.phase -and $phase.run_id -eq $previous.phase.run_id -and
                $phase.scene -eq $previous.phase.scene -and $phase.stamp -eq $previous.phase.stamp) {
                $row.run_id = $phase.run_id
                $row.scene = $phase.scene
            }
            $writer.WriteLine(($row | ConvertTo-Json -Depth 5 -Compress))
        }
        $previous = @{time=$now; cpu=$cpu; phase=$phase}
    }
} finally {
    $writer.Dispose()
    $engine.Dispose()
}
