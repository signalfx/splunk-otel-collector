function Connect-CollectorQuay {
    if (-not $env:CIRCLECI_QUAY_USERNAME -or -not $env:CIRCLECI_QUAY_PASSWORD) {
        throw 'CIRCLECI_QUAY_USERNAME and CIRCLECI_QUAY_PASSWORD are required for Quay login'
    }
    # Redirect stdin directly to avoid re-encoding the password in a PowerShell pipe.
    $passwordFile = [System.IO.Path]::GetTempFileName()
    try {
        [System.IO.File]::WriteAllBytes($passwordFile, [System.Text.Encoding]::UTF8.GetBytes($env:CIRCLECI_QUAY_PASSWORD))
        $loginArguments = @('login', '--username', $env:CIRCLECI_QUAY_USERNAME, '--password-stdin', 'quay.io')
        $login = Start-Process -FilePath 'docker.exe' -ArgumentList $loginArguments `
            -RedirectStandardInput $passwordFile -NoNewWindow -Wait -PassThru -ErrorAction Stop
        if ($login.ExitCode -ne 0) { throw 'Quay login failed' }
    }
    finally {
        [System.IO.File]::Delete($passwordFile)
    }
}

function Publish-CollectorWindowsManifest($Repository, $Tag, $OsVersion) {
    $image = "${Repository}:${Tag}"
    $pushOutput = @(docker push $image)
    $exitCode = $LASTEXITCODE
    $pushOutput | Write-Host
    if ($exitCode -ne 0 -or $pushOutput[-1] -notmatch 'digest: (sha256:[a-f0-9]{64})') {
        throw "Could not push $image and read its digest"
    }
    $source = "${Repository}@$($Matches[1])"

    # The manifest must use this push's image, even if another job moves its tag.
    docker manifest rm $image | Out-Host
    docker manifest create $image $source | Out-Host
    if ($LASTEXITCODE -ne 0) { throw "Could not create manifest for $image" }
    docker manifest annotate --os windows --arch amd64 --os-version $OsVersion $image $source | Out-Host
    if ($LASTEXITCODE -ne 0) { throw "Could not annotate manifest for $image" }
    $manifestOutput = @(docker manifest push $image --purge)
    $exitCode = $LASTEXITCODE
    $manifestOutput | Write-Host
    $digest = $manifestOutput[-1]
    if ($exitCode -ne 0 -or $digest -notmatch '^sha256:[a-f0-9]{64}$') {
        throw "Could not push the manifest for $image and read its digest"
    }
    return "$image $digest"
}
