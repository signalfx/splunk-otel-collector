$ErrorActionPreference = 'Stop'
. "$PSScriptRoot/../windows/collector-docker-publish.ps1"

$env:CIRCLECI_QUAY_USERNAME = 'example+collector'
$env:CIRCLECI_QUAY_PASSWORD = 'fixture-password'
$OutputEncoding = [System.Text.Encoding]::UTF8

function docker {
    $checkLogin = @'
import sys

if sys.argv[1:] != ["login", "--username", "example+collector", "--password-stdin", "quay.io"]:
    sys.exit("Unexpected Docker login arguments")
credential = sys.stdin.buffer.read().removesuffix(b"\n").removesuffix(b"\r")
if credential != b"fixture-password":
    sys.exit("PowerShell changed the credential sent to Docker")
'@
    $input | python3 -c $checkLogin @args
}

Connect-CollectorQuay
if ($OutputEncoding.GetPreamble().Length -eq 0) {
    throw "Quay login changed the caller's output encoding"
}
