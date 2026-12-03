$ErrorActionPreference = 'Stop'
$WarningPreference = 'SilentlyContinue'
[Console]::OutputEncoding = [Text.UTF8Encoding]::new($false)

function Read-Events($Channel, $Query, $Count) {
    try {
        Get-WinEvent -LogName $Channel -FilterXPath $Query -Oldest -MaxEvents $Count
    } catch {
        if ($_.FullyQualifiedErrorId -notlike 'NoMatchingEventsFound,*') { throw }
    }
}

$cursors = ConvertFrom-Json -InputObject $env:SENTRA_EVENT_CURSORS
$events = foreach ($channel in 'System', 'Application') {
    $cursor = $cursors.$channel
    $filter = $null
    if ($cursor.record_id -gt 0) {
        $check = Read-Events $channel "*[System[EventRecordID=$($cursor.record_id)]]" 1
        if ($check -and ([DateTimeOffset]$check.TimeCreated).ToUnixTimeMilliseconds() -eq $cursor.ts) {
            $filter = "EventRecordID > $($cursor.record_id)"
        }
    }
    if (-not $filter) {
        $after = [DateTimeOffset]::FromUnixTimeMilliseconds($cursor.ts).UtcDateTime.ToString('o')
        $filter = "TimeCreated[@SystemTime >= '$after']"
    }
    $query = "*[System[(Level=1 or Level=2 or Level=3) and $filter]]"
    foreach ($event in (Read-Events $channel $query 50)) {
        $message = try { [string]$event.Message } catch { '' }
        if ($message.Length -gt 1800) { $message = $message.Substring(0, 1800) }
        @{
            channel = $channel
            record_id = [int64]$event.RecordId
            event_id = [int]$event.Id
            level = [int]$event.Level
            provider = [string]$event.ProviderName
            ts = ([DateTimeOffset]$event.TimeCreated).ToUnixTimeMilliseconds()
            message = $message
        }
    }
}
ConvertTo-Json -InputObject @($events | Where-Object { $null -ne $_ }) -Depth 4 -Compress
