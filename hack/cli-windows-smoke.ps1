# Smoke-tests a Windows build of the openeverest CLI, as the "CLI on
# Windows" job of ci.yaml runs it. It needs no cluster and no server:
#
#   - --help and version --client-only work;
#   - the config file round-trips under %AppData%\openeverest: auth logout
#     reads a config written at the pre-2.0 apiVersion, removes its only
#     context, and saves it at the current one;
#   - with neither HOME nor KUBECONFIG set, an administration command finds
#     .kube\config in %USERPROFILE% and fails to connect to the cluster it
#     names, rather than failing to find a kubeconfig.
#
# APPDATA and USERPROFILE point at a temporary directory while it runs, so
# the user's own files are never read or written.
#
# Usage: hack/cli-windows-smoke.ps1 -Binary .\openeverest.exe

param(
    [Parameter(Mandatory = $true)]
    [string] $Binary
)

$ErrorActionPreference = 'Stop'
$Binary = (Resolve-Path $Binary).Path

function Invoke-CLI {
    param([string[]] $Arguments)
    # The CLI's standard error is part of the output, not a script error.
    $ErrorActionPreference = 'Continue'
    $output = & $Binary @Arguments 2>&1 | Out-String
    return [pscustomobject]@{ ExitCode = $LASTEXITCODE; Output = $output }
}

function Assert-That {
    param([bool] $Condition, [string] $Message, [string] $Output)
    if (-not $Condition) {
        Write-Host $Output
        throw "FAIL: $Message"
    }
    Write-Host "ok: $Message"
}

$root = Join-Path ([System.IO.Path]::GetTempPath()) ("openeverest-smoke-" + [guid]::NewGuid())
New-Item -ItemType Directory -Path $root | Out-Null
$env:APPDATA = Join-Path $root 'AppData'
$env:USERPROFILE = Join-Path $root 'profile'
New-Item -ItemType Directory -Path $env:APPDATA, $env:USERPROFILE | Out-Null
# client-go prefers %HOME%, then %HOMEDRIVE%%HOMEPATH%, then %USERPROFILE%,
# the first with a .kube\config: keep only the last.
Remove-Item Env:HOME, Env:HOMEDRIVE, Env:HOMEPATH, Env:KUBECONFIG, Env:OPENEVEREST_CONFIG -ErrorAction SilentlyContinue

try {
    $r = Invoke-CLI @('--help')
    Assert-That ($r.ExitCode -eq 0 -and $r.Output -match 'openeverest') '--help' $r.Output

    $r = Invoke-CLI @('version', '--client-only')
    Assert-That ($r.ExitCode -eq 0 -and $r.Output -match 'ProjectName: openeverest' -and $r.Output -match 'Version: v') 'version --client-only' $r.Output

    # The config file round trip.
    $configDir = Join-Path $env:APPDATA 'openeverest'
    $configFile = Join-Path $configDir 'config.yaml'
    New-Item -ItemType Directory -Path $configDir | Out-Null
    @'
apiVersion: config.openeverest.io/v1alpha1
kind: ClientConfig
currentContext: smoke
contexts:
- name: smoke
  context:
    server: smoke-server
    user: smoke-user
servers:
- name: smoke-server
  server:
    url: http://127.0.0.1:1
users:
- name: smoke-user
  user:
    accessToken: a
    refreshToken: r
    expiresAt: 2020-01-01T00:00:00Z
'@ | Set-Content -Path $configFile -Encoding utf8NoBOM
    $r = Invoke-CLI @('auth', 'logout')
    $saved = Get-Content -Raw -Path $configFile
    Assert-That ($r.ExitCode -eq 0) 'auth logout reads and saves the config under %AppData%\openeverest' $r.Output
    Assert-That ($saved -match 'apiVersion: config.openeverest.io/v1\r?\n' -and $saved -notmatch 'smoke') 'the saved config is at apiVersion v1, without the context' $saved

    # No kubeconfig at all: the error names %USERPROFILE%\.kube\config.
    $r = Invoke-CLI @('version')
    $homeFile = [regex]::Escape((Join-Path $env:USERPROFILE '.kube\config'))
    Assert-That ($r.ExitCode -ne 0 -and $r.Output -match 'found no cluster to connect to') 'version without a kubeconfig says so' $r.Output
    Assert-That ($r.Output -match "$homeFile \(not found\)") 'version names %USERPROFILE%\.kube\config' $r.Output

    # A KUBECONFIG that names a file that isn't there: the error names it.
    $env:KUBECONFIG = Join-Path $root 'confg'
    $r = Invoke-CLI @('version')
    Remove-Item Env:KUBECONFIG
    Assert-That ($r.ExitCode -ne 0 -and $r.Output -match ([regex]::Escape((Join-Path $root 'confg')) + ' \(not found\)')) 'version names the file KUBECONFIG lists' $r.Output

    # The kubeconfig from the default path, with HOME unset.
    $kubeDir = Join-Path $env:USERPROFILE '.kube'
    New-Item -ItemType Directory -Path $kubeDir | Out-Null
    @'
apiVersion: v1
kind: Config
clusters:
- name: smoke
  cluster:
    server: https://127.0.0.1:1
users:
- name: smoke
  user:
    token: t
contexts:
- name: smoke
  context:
    cluster: smoke
    user: smoke
current-context: smoke
'@ | Set-Content -Path (Join-Path $kubeDir 'config') -Encoding utf8NoBOM
    $r = Invoke-CLI @('version')
    Assert-That ($r.ExitCode -ne 0) 'version fails without a cluster' $r.Output
    Assert-That ($r.Output -notmatch 'could not load the kubeconfig') 'version finds %USERPROFILE%\.kube\config' $r.Output
    Assert-That ($r.Output -match '127\.0\.0\.1:1') 'version tries the cluster the kubeconfig names' $r.Output

    # A KUBECONFIG no shell expanded, as from an env file.
    $env:KUBECONFIG = '~\.kube\config'
    $r = Invoke-CLI @('version')
    Remove-Item Env:KUBECONFIG
    Assert-That ($r.ExitCode -ne 0 -and $r.Output -match '127\.0\.0\.1:1') 'KUBECONFIG=~\.kube\config names %USERPROFILE%\.kube\config' $r.Output
}
finally {
    Remove-Item -Recurse -Force -Path $root -ErrorAction SilentlyContinue
}

# Every check passed. The last command run, version, failed on purpose,
# and GitHub's pwsh wrapper exits with $LASTEXITCODE: reset it.
exit 0
