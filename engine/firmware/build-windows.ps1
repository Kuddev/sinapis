param([Parameter(Mandatory)][string]$Work, [Parameter(Mandatory)][string]$Dependencies)
$ErrorActionPreference = 'Stop'
$PSNativeCommandUseErrorActionPreference = $true
$Work = [IO.Path]::GetFullPath($Work)
$Dependencies = [IO.Path]::GetFullPath($Dependencies)
foreach ($library in @('libz.lib', 'libcrypto.lib', 'lzfse.lib', 'lzma.lib')) {
    if (-not (Test-Path -LiteralPath "$Dependencies/lib/$library" -PathType Leaf)) {
        throw "Missing pinned firmware link dependency: $library"
    }
}
python "$PSScriptRoot/prepare-portable.py" $Work
$version = (swift --version) -join "`n"
if ($version -notmatch 'Swift version 6\.4\.1') { throw "Unexpected toolchain: $version" }
$version | Set-Content -Encoding utf8 "$Work/swift-version.txt"
$env:Path = "$Dependencies/bin;$env:Path"
Push-Location "$Work/portable"
try {
    swift build --configuration release --jobs 2 `
        -Xcc "-I$Dependencies/include" -Xswiftc "-L$Dependencies/lib"
    $binary = Get-ChildItem .build -Filter sinapis-firmware.exe -Recurse |
        Where-Object { $_.Directory.Name -match '^release$|^Release-' }
    if (@($binary).Count -ne 1) { throw 'Expected one release firmware executable' }
    $binary.FullName | Set-Content -Encoding utf8 "$Work/binary-path.txt"
    python "$PSScriptRoot/test_portable.py" $binary.FullName --report "$Work/portable-checks.json"
} finally { Pop-Location }
