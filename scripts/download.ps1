# FetchMoona Download with Live Progress
# Usage: .\scripts\download.ps1 -Url "https://..." [-Author "name"] [-Title "title"] [-Platform "tiktok"]
param(
    [Parameter(Mandatory=$true)][string]$Url,
    [string]$Author = "",
    [string]$Title = "",
    [string]$Platform = "",
    [string]$Server = "http://127.0.0.1:9090"
)

[Console]::OutputEncoding = [System.Text.Encoding]::UTF8
$OutputEncoding = [System.Text.Encoding]::UTF8

# Start download
$reqObj = @{ url = $Url }
if ($Author) { $reqObj.author = $Author }
if ($Title) { $reqObj.title = $Title }
if ($Platform) { $reqObj.platform = $Platform }
$body = $reqObj | ConvertTo-Json
$bodyBytes = [System.Text.Encoding]::UTF8.GetBytes($body)

try {
    $resp = Invoke-WebRequest -Uri "$Server/api/v1/download" -Method Post -ContentType "application/json; charset=utf-8" -Body $bodyBytes -TimeoutSec 10
} catch {
    Write-Host "  FAILED to start download: $_" -ForegroundColor Red
    exit 1
}

$json = $resp.Content | ConvertFrom-Json
if (-not $json.ok) {
    Write-Host "  ERROR: $($json.message)" -ForegroundColor Red
    exit 1
}

$taskId = $json.data.task_id
Write-Host ""
Write-Host "  Download started" -ForegroundColor Cyan
Write-Host "  Task: $taskId" -ForegroundColor DarkGray
Write-Host ""

# Overwrite current line (works in interactive PS 5.1+ and pwsh)
function Clear-Line {
    try {
        $pos = $Host.UI.RawUI.CursorPosition
        $pos.X = 0
        $Host.UI.RawUI.CursorPosition = $pos
        $width = $Host.UI.RawUI.WindowSize.Width
        Write-Host (" " * ($width - 1)) -NoNewline
        $pos.X = 0
        $Host.UI.RawUI.CursorPosition = $pos
    } catch {
        # Fallback: carriage return (works in most terminals)
        Write-Host "`r$(' ' * 100)`r" -NoNewline
    }
}

$barWidth = 40
$spinner = @("|", "/", "-", "\")
$spinIdx = 0
$startTime = Get-Date

while ($true) {
    Start-Sleep -Milliseconds 300

    try {
        $status = Invoke-RestMethod -Uri "$Server/api/v1/download/$taskId" -TimeoutSec 5
    } catch {
        continue
    }

    $s = $status.data
    $state = $s.status

    if ($state -eq "completed") {
        Clear-Line
        $bar = "=" * $barWidth
        Write-Host "  [$bar] 100% DONE" -ForegroundColor Green
        Write-Host ""
        $sizeMB = [math]::Round($s.total_size / 1MB, 2)
        $elapsed = [math]::Round(((Get-Date) - $startTime).TotalSeconds, 1)
        $speed = if ($elapsed -gt 0) { [math]::Round($sizeMB / $elapsed, 1) } else { 0 }
        Write-Host "  $sizeMB MB in ${elapsed}s ($speed MB/s)" -ForegroundColor Green
        Write-Host "  $($s.output_path)" -ForegroundColor White
        Write-Host ""
        break
    }

    if ($state -eq "failed") {
        Clear-Line
        Write-Host "  FAILED: $($s.error)" -ForegroundColor Red
        Write-Host ""
        exit 1
    }

    if ($state -eq "cancelled") {
        Clear-Line
        Write-Host "  CANCELLED" -ForegroundColor Yellow
        Write-Host ""
        exit 0
    }

    # Calculate progress
    $total = $s.total_size
    $downloaded = $s.downloaded
    $chunks = $s.chunks_done
    $chunksTotal = $s.chunks_total

    if ($total -gt 0) {
        $pct = [math]::Min(100, [math]::Round(($downloaded / $total) * 100))
        $filled = [math]::Floor($barWidth * $pct / 100)
        $empty = $barWidth - $filled - 1

        if ($filled -ge $barWidth) {
            $bar = "=" * $barWidth
        } else {
            $bar = ("=" * $filled) + ">" + (" " * [math]::Max(0, $empty))
        }

        $spin = $spinner[$spinIdx % 4]
        $spinIdx++

        $dlMB = [math]::Round($downloaded / 1MB, 1)
        $totalMB = [math]::Round($total / 1MB, 1)

        # Workers in flight
        $inFlight = [math]::Min(12, $chunksTotal - $chunks)
        if ($inFlight -lt 0) { $inFlight = 0 }

        $elapsed = [math]::Round(((Get-Date) - $startTime).TotalSeconds, 1)
        $speed = if ($elapsed -gt 0) { [math]::Round($dlMB / $elapsed, 1) } else { 0 }

        Clear-Line
        Write-Host "  $spin [$bar] $pct% $dlMB/$($totalMB)MB ${speed}MB/s W:$inFlight [$chunks/$chunksTotal]" -NoNewline -ForegroundColor Cyan
    } else {
        $spin = $spinner[$spinIdx % 4]
        $spinIdx++
        Clear-Line
        Write-Host "  $spin Probing..." -NoNewline -ForegroundColor Yellow
    }
}
