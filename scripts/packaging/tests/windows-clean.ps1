# Exercise only binary removal in a fresh temporary folder. Never run clean.ps1.
$ErrorActionPreference = "Stop"
$source = Join-Path $PSScriptRoot "../../clean.ps1"
$tokens = $null
$errors = $null
$ast = [System.Management.Automation.Language.Parser]::ParseFile($source, [ref]$tokens, [ref]$errors)
if ($errors.Count) { throw "Cleanup source does not parse." }
$helper = $ast.Find({
    param($node)
    $node -is [System.Management.Automation.Language.FunctionDefinitionAst] -and $node.Name -eq "Remove-RouterBinaries"
}, $true)
if (-not $helper) { throw "Missing binary cleanup helper." }
. ([scriptblock]::Create($helper.Extent.Text))

$dir = Join-Path ([IO.Path]::GetTempPath()) ("shared [tools] " + [guid]::NewGuid())
$names = @("zzrouter.exe", "zzrouter-node.exe", "zzrouter-launcher.exe")
$unrelated = Join-Path $dir "another-tool.exe"
[IO.Directory]::CreateDirectory($dir) | Out-Null
try {
    foreach ($name in $names) { [IO.File]::WriteAllText((Join-Path $dir $name), "fixture") }
    [IO.File]::WriteAllText($unrelated, "preserve")
    if (Remove-RouterBinaries $dir -DefaultLocation) { throw "Shared directory must stay on PATH." }
    if ([IO.File]::ReadAllText($unrelated) -ne "preserve") { throw "Unrelated tool was changed." }
    foreach ($name in $names) {
        if ([IO.File]::Exists((Join-Path $dir $name))) { throw "Failed to remove $name." }
    }
    [IO.File]::Delete($unrelated)
    if (Remove-RouterBinaries $dir) { throw "Custom directory must stay on PATH." }
    if (-not (Remove-RouterBinaries $dir -DefaultLocation)) { throw "Empty default directory was retained." }
    if ([IO.Directory]::Exists($dir)) { throw "Cleanup reported success without removing the empty directory." }
} finally {
    if ([IO.Directory]::Exists($dir)) {
        foreach ($name in $names) { [IO.File]::Delete((Join-Path $dir $name)) }
        [IO.File]::Delete($unrelated)
        [IO.Directory]::Delete($dir, $false)
    }
}
Write-Output "Windows binary cleanup fixture passed."
