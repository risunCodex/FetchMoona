# FetchMoona — Extract + Download (auto filename)
# Usage: .\scripts\fetch.ps1 "https://tiktok.com/..." or any supported URL
param(
    [Parameter(Mandatory=$true, Position=0)][string]$Url,
    [int]$Index = 0,
    [string]$Server = "http://127.0.0.1:9090",
    [string]$OutDir = "."
)

[Console]::OutputEncoding = [System.Text.Encoding]::UTF8
$OutputEncoding = [System.Text.Encoding]::UTF8

# --- Extract ---
Write-Host ""
Write-Host "  Extracting..." -ForegroundColor Yellow -NoNewline

$extractBody = [System.Text.Encoding]::UTF8.GetBytes((@{ url = $Url } | ConvertTo-Json))
try {
    $resp = Invoke-WebRequest -Uri "$Server/v1/extract" -Method Post -ContentType "application/json; charset=utf-8" -Body $extractBody -TimeoutSec 30
} catch {
    Write-Host " FAILED" -ForegroundColor Red
    Write-Host "  $_" -ForegroundColor Red
    exit 1
}

$json = ($resp.Content | ConvertFrom-Json)
if (-not $json.ok) {
    Write-Host " FAILED" -ForegroundColor Red
    Write-Host "  $($json.message)" -ForegroundColor Red
    exit 1
}

$data = $json.data
$mediaCount = $data.media.Count
Write-Host " OK" -ForegroundColor Green
Write-Host ""
Write-Host "  Platform:  $($data.platform)" -ForegroundColor White
Write-Host "  Author:    $($data.author)" -ForegroundColor White
Write-Host "  Title:     $($data.title)" -ForegroundColor DarkGray
Write-Host "  Thumbnail: $($data.thumbnail)" -ForegroundColor DarkGray
Write-Host "  Media:     $mediaCount item(s)" -ForegroundColor White
Write-Host ""

# List media items
for ($i = 0; $i -lt $mediaCount; $i++) {
    $m = $data.media[$i]
    $sizeMB = if ($m.file_size -gt 0) { "$([math]::Round($m.file_size / 1MB, 1))MB" } else { "?" }
    $marker = if ($i -eq $Index) { ">>>" } else { "   " }
    $color = if ($i -eq $Index) { "Cyan" } else { "Gray" }
    Write-Host "  $marker [$i] $($m.quality) | $sizeMB | $($m.filename)" -ForegroundColor $color
}
Write-Host ""

# Pick media item
if ($Index -ge $mediaCount) {
    Write-Host "  Index $Index out of range (0-$($mediaCount-1))" -ForegroundColor Red
    exit 1
}

$selected = $data.media[$Index]
$downloadUrl = $selected.url
$filename = $selected.filename

if (-not $filename) {
    # Fallback: generate from extract metadata
    $filename = "$($data.author)_$($data.title).$($selected.ext)"
}

# Check if merge is needed (YouTube 4K, etc.)
$needsMerge = $selected.needs_merge -eq $true
$audioUrl = $selected.audio_url

if ($needsMerge -and $audioUrl) {
    Write-Host "  Downloading + Merging: $filename" -ForegroundColor Cyan
    Write-Host "  (video + audio -> mp4)" -ForegroundColor DarkGray
} else {
    Write-Host "  Downloading: $filename" -ForegroundColor Cyan
}
Write-Host ""

# --- Download with progress ---
# source_url = page URL that was extracted; backend uses it as CDN Referer (no per-CDN map).
$dlPayload = @{ url = $downloadUrl; filename = $filename }
if ($data.source_url) {
    $dlPayload.source_url = $data.source_url
} elseif ($Url) {
    $dlPayload.source_url = $Url
}
if ($needsMerge -and $audioUrl) {
    $dlPayload.audio_url = $audioUrl
}
$dlBody = $dlPayload | ConvertTo-Json
$dlBytes = [System.Text.Encoding]::UTF8.GetBytes($dlBody)

try {
    $dlResp = Invoke-WebRequest -Uri "$Server/v1/download" -Method Post -ContentType "application/json; charset=utf-8" -Body $dlBytes -TimeoutSec 10
} catch {
    Write-Host "  FAILED to start download: $_" -ForegroundColor Red
    exit 1
}

$dlJson = $dlResp.Content | ConvertFrom-Json
if (-not $dlJson.ok) {
    Write-Host "  ERROR: $($dlJson.message)" -ForegroundColor Red
    exit 1
}

$taskId = $dlJson.data.task_id

# Progress loop
$barWidth = 40
$spinner = @("|", "/", "-", "\")
$spinIdx = 0
$startTime = Get-Date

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
        Write-Host "`r$(' ' * 100)`r" -NoNewline
    }
}

while ($true) {
    Start-Sleep -Milliseconds 300

    try {
        $status = Invoke-RestMethod -Uri "$Server/v1/download/$taskId" -TimeoutSec 5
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
        Write-Host ""

        # --- Download file to local ---
        $localPath = Join-Path (Resolve-Path $OutDir) $filename
        Write-Host "  Saving to local: $localPath" -ForegroundColor Yellow -NoNewline
        try {
            $wc = New-Object System.Net.WebClient
            $wc.DownloadFile("$Server/v1/download/$taskId/file", $localPath)
            $wc.Dispose()
            $localSize = [math]::Round((Get-Item -LiteralPath $localPath).Length / 1MB, 2)
            Write-Host " OK ($localSize MB)" -ForegroundColor Green
        } catch {
            Write-Host " FAILED" -ForegroundColor Red
            Write-Host "  $_" -ForegroundColor Red
        }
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
