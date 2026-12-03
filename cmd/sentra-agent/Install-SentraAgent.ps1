[CmdletBinding()]
param(
    [Parameter(Mandatory)] [string]$Server,
    [Parameter(Mandatory)] [string]$Token,
    [string]$Pin,
    [string]$Services = 'EventLog,Spooler',
    [string]$AgentPath = (Join-Path $PSScriptRoot 'sentra-agent-windows-amd64.exe')
)

$ErrorActionPreference = 'Stop'
$identity = [Security.Principal.WindowsIdentity]::GetCurrent()
$principal = [Security.Principal.WindowsPrincipal]::new($identity)
if (-not $principal.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) {
    throw 'Run PowerShell as Administrator to install Sentra Agent.'
}
if (-not [Environment]::Is64BitProcess) { throw 'Use 64-bit Windows PowerShell.' }
$source = Get-Item -LiteralPath $AgentPath
if ($source.PSIsContainer) { throw 'AgentPath must be the sentra-agent-windows-amd64.exe file.' }

$parent = Join-Path $env:ProgramFiles 'Sentra'
$homeDir = Join-Path $parent 'Agent'
foreach ($directory in @($parent, $homeDir)) {
    $item = if (Test-Path -LiteralPath $directory) { Get-Item -LiteralPath $directory } else { New-Item -Path $directory -ItemType Directory }
    if (-not $item.PSIsContainer -or ($item.Attributes -band [IO.FileAttributes]::ReparsePoint)) {
        throw "Invalid installation directory: $directory"
    }
}
# Agent credentials, event checkpoints and executable are accessible only to administrators and SYSTEM.
$acl = [Security.AccessControl.DirectorySecurity]::new()
$acl.SetSecurityDescriptorSddlForm('O:BAG:BAD:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)')
Set-Acl -LiteralPath $homeDir -AclObject $acl

$name = 'SentraAgent'
$service = Get-Service -Name $name -ErrorAction SilentlyContinue
$exe = Join-Path $homeDir 'sentra-agent.exe'
$config = Join-Path $homeDir 'agent.json'
$binaryPath = '"{0}" service --config "{1}"' -f $exe, $config
if ($service) {
    $registered = Get-CimInstance -ClassName Win32_Service -Filter "Name = '$name'"
    if ($registered.PathName -ne $binaryPath -or $registered.StartName -ne 'LocalSystem') {
        throw "A service named $name already exists with a different configuration."
    }
}

# Register first so an invalid token does not interrupt a running installation.
$argsList = @('enroll', '--server', $Server, '--config', $config, "--services=$Services")
if ($Pin) { $argsList += @('--pin', $Pin) }
$previousToken = $env:SENTRA_ENROLL_TOKEN
$env:SENTRA_ENROLL_TOKEN = $Token
try {
    & $source.FullName @argsList
    if ($LASTEXITCODE -ne 0) { throw 'Agent registration failed.' }
} finally {
    $env:SENTRA_ENROLL_TOKEN = $previousToken
}
if ($service -and $service.Status -ne 'Stopped') {
    Stop-Service -Name $name
    $service.WaitForStatus([ServiceProcess.ServiceControllerStatus]::Stopped, [TimeSpan]::FromSeconds(20))
}
if ($source.FullName -ne $exe) { Copy-Item -LiteralPath $source.FullName -Destination $exe -Force }
if (-not $service) {
    New-Service -Name $name -BinaryPathName $binaryPath -DisplayName 'Sentra Monitoring Agent' -StartupType Automatic | Out-Null
} else {
    Set-Service -Name $name -StartupType Automatic
}
Start-Service -Name $name
Get-Service -Name $name
