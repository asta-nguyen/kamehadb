# Installs KamehaDB on Windows (x86_64):
#
#   irm https://github.com/asta-nguyen/kamehadb/releases/latest/download/install.ps1 | iex
#
# Downloads the latest release, checks its sha256, and installs it under
# %LOCALAPPDATA%\KamehaDB\app with a Start-menu shortcut, a Desktop shortcut on
# the first install, and the `kamehadb` command on the user PATH. Running it
# again updates the install in place.
#
# KAMEHADB_APP_DIR names the install folder; KAMEHADB_RELEASES_URL points the
# script at another release (default: the latest GitHub release).
#
# Keep this file ASCII without a byte-order mark: it runs through `irm | iex`,
# where Windows PowerShell 5.1 can misread UTF-8 and turn a mark or a
# non-ASCII character into stray text. It throws instead of calling `exit`,
# because `exit` inside `iex` would close the user's PowerShell window.
& {
    $ErrorActionPreference = "Stop"
    # The progress bar makes Invoke-WebRequest many times slower on 5.1.
    $ProgressPreference = "SilentlyContinue"
    # Windows PowerShell 5.1 may still default to TLS 1.0, which GitHub refuses.
    [Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12

    $releases = if ($env:KAMEHADB_RELEASES_URL) { $env:KAMEHADB_RELEASES_URL } else {
        "https://github.com/asta-nguyen/kamehadb/releases/latest/download"
    }
    $installDir = if ($env:KAMEHADB_APP_DIR) { $env:KAMEHADB_APP_DIR } else {
        Join-Path $env:LOCALAPPDATA "KamehaDB\app"
    }
    $target = "windows-x86_64"

    function Fail($message) {
        throw "kamehadb: $message"
    }

    if (-not [Environment]::Is64BitOperatingSystem) {
        Fail "KamehaDB needs 64-bit Windows"
    }

    # The release names its files in latest.json so the installer never
    # guesses a version number.
    $manifestUrl = "$releases/latest.json"
    try {
        $manifest = Invoke-RestMethod -Uri $manifestUrl -UseBasicParsing
    } catch {
        Fail "cannot read $manifestUrl"
    }
    $url = $manifest.targets.$target.url
    $sha = $manifest.targets.$target.sha256
    if (-not $url -or -not $sha) { Fail "the release has no $target build yet" }

    Write-Host "Installing KamehaDB $($manifest.version) for $target ..."
    $temp = Join-Path $env:TEMP "kamehadb-install-$([guid]::NewGuid().ToString('N'))"
    New-Item -ItemType Directory -Force $temp | Out-Null
    try {
        $download = Join-Path $temp "kamehadb.exe"
        try {
            Invoke-WebRequest -Uri $url -OutFile $download -UseBasicParsing
        } catch {
            Fail "download failed"
        }
        $actual = (Get-FileHash $download -Algorithm SHA256).Hash.ToLowerInvariant()
        if ($actual -ne $sha.ToLowerInvariant()) {
            Fail "download is damaged (checksum mismatch); try again"
        }

        $firstInstall = -not (Test-Path $installDir)
        New-Item -ItemType Directory -Force $installDir | Out-Null
        $exe = Join-Path $installDir "kamehadb.exe"
        # Copies moved aside by earlier updates go once nothing runs them.
        Get-ChildItem -Path $installDir -Filter "kamehadb.exe.*old" -ErrorAction SilentlyContinue |
            Remove-Item -Force -ErrorAction SilentlyContinue
        if (Test-Path $exe) {
            # Windows can rename an executable that is running but not
            # overwrite it, so the current copy moves aside and keeps working
            # until it exits.
            Move-Item -Force $exe "$exe.$([guid]::NewGuid().ToString('N')).old"
        }
        Copy-Item -Force $download $exe

        # `kamehadb` on the user PATH, pointing at the app beside it.
        $launcher = Join-Path $installDir "kamehadb.cmd"
        Set-Content -Path $launcher -Value "@echo off`r`nstart `"`" `"%~dp0kamehadb.exe`" %*" -Encoding ASCII
        $userPath = [Environment]::GetEnvironmentVariable("Path", "User")
        if (-not $userPath) { $userPath = "" }
        if (($userPath -split ";") -notcontains $installDir) {
            $joined = if ($userPath) { "$($userPath.TrimEnd(';'));$installDir" } else { $installDir }
            [Environment]::SetEnvironmentVariable("Path", $joined, "User")
        }

        # Shortcuts so the app is easy to find without a shell. The Start-menu
        # one is refreshed on every run; the Desktop one is made on the first
        # install only, so an update does not bring back a shortcut the user
        # deleted.
        $shell = New-Object -ComObject WScript.Shell
        $folders = @([Environment]::GetFolderPath("Programs"))
        if ($firstInstall) { $folders += [Environment]::GetFolderPath("Desktop") }
        foreach ($folder in $folders) {
            $shortcut = $shell.CreateShortcut((Join-Path $folder "KamehaDB.lnk"))
            $shortcut.TargetPath = $exe
            $shortcut.WorkingDirectory = $installDir
            $shortcut.Save()
        }

        Write-Host ""
        Write-Host "  KamehaDB $($manifest.version) installed in $installDir" -ForegroundColor Green
        Write-Host ""
        Write-Host "  Launch it from the Start menu, or restart your terminal and run:" -ForegroundColor Gray
        Write-Host "    kamehadb" -ForegroundColor Cyan
        $running = Get-Process -Name kamehadb -ErrorAction SilentlyContinue |
            Where-Object { $_.Path -and $_.Path -like "$installDir\*" }
        if ($running) {
            Write-Host ""
            Write-Host "  Quit and reopen KamehaDB to use the new version." -ForegroundColor Yellow
        }
        Write-Host ""
    } finally {
        Remove-Item -Recurse -Force $temp -ErrorAction SilentlyContinue
    }
}
