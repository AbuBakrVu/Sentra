$ErrorActionPreference = 'Stop'
$WarningPreference = 'SilentlyContinue'
[Console]::OutputEncoding = [Text.UTF8Encoding]::new($false)

$os = Get-CimInstance -ClassName Win32_OperatingSystem
$cpu = try { Get-CimInstance -ClassName Win32_PerfFormattedData_PerfOS_Processor -Filter "Name = '_Total'" } catch { $null }
$cpuModel = try { (Get-CimInstance -ClassName Win32_Processor | Select-Object -First 1).Name } catch { '' }
$machineGuid = (Get-ItemProperty -LiteralPath 'HKLM:\SOFTWARE\Microsoft\Cryptography' -Name MachineGuid).MachineGuid
$smbiosUUID = try { (Get-CimInstance -ClassName Win32_ComputerSystemProduct).UUID } catch { '' }
$volumes = try {
    Get-CimInstance -ClassName Win32_LogicalDisk -Filter 'DriveType = 3' |
        Select-Object DeviceID, Size, FreeSpace
} catch { }
$network = try {
    Get-CimInstance -ClassName Win32_PerfRawData_Tcpip_NetworkInterface |
        Where-Object { $_.Name -ne '_Total' } |
        Select-Object Name, BytesReceivedPersec, BytesSentPersec, PacketsReceivedErrors, PacketsOutboundErrors, Timestamp_PerfTime, Frequency_PerfTime
} catch { }
$diskIO = try {
    Get-CimInstance -ClassName Win32_PerfRawData_PerfDisk_LogicalDisk |
        Where-Object { $_.Name -ne '_Total' } |
        Select-Object Name, DiskReadBytesPersec, DiskWriteBytesPersec, AvgDisksecPerRead, AvgDisksecPerRead_Base, AvgDisksecPerWrite, AvgDisksecPerWrite_Base, Timestamp_PerfTime, Frequency_PerfTime
} catch { }
$physical = if ($env:SENTRA_READ_PHYSICAL_DISKS -eq '1') {
    try {
        Get-PhysicalDisk | ForEach-Object {
            $disk = $_
            $reliability = try { $disk | Get-StorageReliabilityCounter } catch { $null }
            @{
                Id = [string]$disk.DeviceId
                Name = [string]$disk.FriendlyName
                Bus = [string]$disk.BusType
                Health = [string]$disk.HealthStatus
                Temperature = $reliability.Temperature
                Wear = $reliability.Wear
                ReadErrors = $reliability.ReadErrorsUncorrected
                WriteErrors = $reliability.WriteErrorsUncorrected
            }
        }
    } catch { }
}
$services = if ($env:SENTRA_WINDOWS_SERVICES) {
    $serviceMap = @{}
    foreach ($service in Get-Service) { $serviceMap[$service.Name] = $service }
    foreach ($name in (ConvertFrom-Json -InputObject $env:SENTRA_WINDOWS_SERVICES)) {
        $service = $serviceMap[$name]
        @{
            Name = $name
            State = if ($service) { [int]$service.Status } else { 0 }
        }
    }
}

ConvertTo-Json -Depth 5 -Compress -InputObject @{
    OSName = [string]$os.Caption
    Build = [string]$os.Version
    BootTime = ([DateTimeOffset]$os.LastBootUpTime).ToUnixTimeSeconds()
    CPUModel = [string]$cpuModel
    CPU = $cpu.PercentProcessorTime
    TotalKiB = [uint64]$os.TotalVisibleMemorySize
    FreeKiB = [uint64]$os.FreePhysicalMemory
    MachineGuid = [string]$machineGuid
    SMBIOSUUID = [string]$smbiosUUID
    Volumes = @($volumes | Where-Object { $null -ne $_ })
    Network = @($network | Where-Object { $null -ne $_ })
    DiskIO = @($diskIO | Where-Object { $null -ne $_ })
    Physical = @($physical | Where-Object { $null -ne $_ })
    Services = @($services | Where-Object { $null -ne $_ })
}
