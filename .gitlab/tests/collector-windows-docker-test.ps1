$ErrorActionPreference = 'Stop'
. "$PSScriptRoot/../windows/collector-docker-publish.ps1"

$env:CIRCLECI_QUAY_USERNAME = 'example+collector'
$env:CIRCLECI_QUAY_PASSWORD = 'fixture-' + [char]0xe9
$OutputEncoding = [System.Text.Encoding]::UTF8
$python = Get-Command python, python3 -CommandType Application -ErrorAction SilentlyContinue | Select-Object -First 1
if (-not $python) { throw 'Python is required for the Docker login fixture' }

# Fail the test without contacting Quay if the helper goes back to piping the password.
function docker { throw 'Expected direct stdin redirection for Docker login' }

function Start-Process {
    [CmdletBinding()]
    param(
        [string]$FilePath,
        [string[]]$ArgumentList,
        [string]$RedirectStandardInput,
        [switch]$NoNewWindow,
        [switch]$Wait,
        [switch]$PassThru
    )
    if ($FilePath -ne 'docker.exe' -or
        ($ArgumentList -join ' ') -ne 'login --username example+collector --password-stdin quay.io') {
        throw 'Unexpected Docker login arguments'
    }
    $script:passwordFile = $RedirectStandardInput
    $PSBoundParameters['FilePath'] = $python.Source
    $PSBoundParameters['ArgumentList'] = @('"{0}"' -f $fixture)
    Microsoft.PowerShell.Management\Start-Process @PSBoundParameters
}

$fixture = [System.IO.Path]::GetTempFileName()
try {
    [System.IO.File]::WriteAllText($fixture, @'
import os
import sys

password = sys.stdin.buffer.read()
# PowerShell on Unix writes a final LF. Windows redirects the file handle directly.
if os.name != "nt":
    password = password.removesuffix(b"\n")
if password != b"fixture-\xc3\xa9":
    sys.exit("Docker received unexpected password bytes")
sys.exit(int(os.environ["QUAY_LOGIN_TEST_EXIT_CODE"]))
'@)
    $env:QUAY_LOGIN_TEST_EXIT_CODE = '0'
    Connect-CollectorQuay
    if (Test-Path -LiteralPath $passwordFile) { throw 'Password file remained after a successful login' }
    if ($OutputEncoding.GetPreamble().Length -eq 0) { throw 'Quay login changed the caller output encoding' }

    $env:QUAY_LOGIN_TEST_EXIT_CODE = '42'
    try {
        Connect-CollectorQuay
        throw 'Docker login unexpectedly succeeded'
    }
    catch {
        if ($_.Exception.Message -ne 'Quay login failed') { throw }
    }
    if (Test-Path -LiteralPath $passwordFile) { throw 'Password file remained after a failed login' }
}
finally {
    [System.IO.File]::Delete($fixture)
}
