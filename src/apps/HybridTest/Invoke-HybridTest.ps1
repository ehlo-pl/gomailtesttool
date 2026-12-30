<#
.SYNOPSIS
Runs hybridtest with the secrets of a config file, without storing them in clear text.

.DESCRIPTION
Asks once for the value of every ${NAME} in the config file that is not already
an environment variable, and saves the values in <config>.secrets.xml. Windows
encrypts them (DPAPI): only the same user on the same computer can read them.
The values are environment variables only while hybridtest runs.

.PARAMETER Config
The YAML config file.

.PARAMETER Reset
Ask for all values again, for example after a password change.

.PARAMETER Exe
The hybridtest program, if it is not in the PATH.

.PARAMETER Command
The hybridtest command and its options. Default: validate.

.EXAMPLE
.\Invoke-HybridTest.ps1 -Config .\hybrid.yaml validate --connect

.EXAMPLE
.\Invoke-HybridTest.ps1 -Config .\hybrid.yaml run --suite access
#>
param(
    [Parameter(Mandatory)][string]$Config,
    [switch]$Reset,
    [string]$Exe = 'hybridtest',
    [Parameter(ValueFromRemainingArguments)][string[]]$Command = @('validate')
)
$ErrorActionPreference = 'Stop'

# Export-Clixml encrypts a SecureString on Windows only.
if ($env:OS -ne 'Windows_NT') { throw 'This script needs Windows: elsewhere the secrets would not be encrypted.' }

$store = "$Config.secrets.xml"
$secrets = @{}
if ((Test-Path -LiteralPath $store) -and -not $Reset) {
    try { $secrets = Import-Clixml -LiteralPath $store }
    catch { throw "Cannot read $store. It works only for the user and computer that created it; use -Reset to enter the values again. $_" }
}

# Names used as ${NAME} in the YAML, without comments.
$yaml = (Get-Content -LiteralPath $Config) -replace '(^|\s)#.*$'
$names = [regex]::Matches($yaml -join "`n", '\$\{([A-Za-z_][A-Za-z0-9_]*)\}') |
    ForEach-Object { $_.Groups[1].Value } | Sort-Object -Unique
$names = @($names | Where-Object { -not (Test-Path "Env:$_") })

$missing = @($names | Where-Object { -not $secrets.ContainsKey($_) })
foreach ($n in $missing) {
    $value = Read-Host "Value for $n" -AsSecureString
    if ($value.Length -eq 0) { throw "No value given for $n; nothing was saved." }
    $secrets[$n] = $value
}
if ($missing) { $secrets | Export-Clixml -LiteralPath $store }

try {
    foreach ($n in $names) {
        Set-Item "Env:$n" ([Net.NetworkCredential]::new('', $secrets[$n]).Password)
    }
    & $Exe @Command --config $Config
    $code = $LASTEXITCODE
} finally {
    foreach ($n in $names) { Remove-Item "Env:$n" -ErrorAction SilentlyContinue }
}
exit $code
