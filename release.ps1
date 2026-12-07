param(
    [Parameter(Mandatory = $true)]
    [string]$Version
)

$ErrorActionPreference = "Stop"

function Run($cmd, $argsList) {
    & $cmd @argsList
    if ($LASTEXITCODE -ne 0) { throw "$cmd $($argsList -join ' ') failed" }
}

if ($Version -notmatch '^v\d+\.\d+\.\d+$') {
    throw "Version must look like v0.1.0"
}

if (-not (Get-Command gh -ErrorAction SilentlyContinue)) {
    throw "GitHub CLI (gh) not found. Install it from https://cli.github.com and run: gh auth login"
}

if (git status --porcelain) {
    throw "You have uncommitted changes. Commit or stash them first."
}

if (git tag --list $Version) {
    throw "Tag $Version already exists."
}

$targets = @(
    @{ OS = "windows"; Arch = "amd64"; Ext = ".exe" },
    @{ OS = "linux";   Arch = "amd64"; Ext = "" },
    @{ OS = "linux";   Arch = "arm64"; Ext = "" },
    @{ OS = "darwin";  Arch = "arm64"; Ext = "" }
)

if (Test-Path dist) { Remove-Item dist -Recurse -Force }
New-Item -ItemType Directory dist | Out-Null

$saved = @{ GOOS = $env:GOOS; GOARCH = $env:GOARCH; CGO_ENABLED = $env:CGO_ENABLED }
try {
    foreach ($t in $targets) {
        $out = "dist/overbook-$Version-$($t.OS)-$($t.Arch)$($t.Ext)"
        Write-Host "building $out"
        $env:GOOS = $t.OS
        $env:GOARCH = $t.Arch
        $env:CGO_ENABLED = "0"
        Run go @("build", "-trimpath", "-ldflags=-s -w", "-o", $out, "./main")
    }
}
finally {
    $env:GOOS = $saved.GOOS
    $env:GOARCH = $saved.GOARCH
    $env:CGO_ENABLED = $saved.CGO_ENABLED
}

$files = Get-ChildItem dist -File
$files | ForEach-Object {
    $hash = (Get-FileHash $_.FullName -Algorithm SHA256).Hash.ToLower()
    "$hash  $($_.Name)"
} | Set-Content -Encoding ascii dist/checksums.txt

Write-Host "tagging $Version"
Run git @("tag", "-a", $Version, "-m", "Release $Version")
Run git @("push", "origin", $Version)

Write-Host "creating GitHub release"
$assets = (Get-ChildItem dist -File).FullName
Run gh (@("release", "create", $Version) + $assets + @("--title", $Version, "--generate-notes"))

Write-Host "done: $Version released"