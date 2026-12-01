# Signs one Windows file with Azure Artifact Signing (Superbullet, LLC's "AgentPing" Public Trust profile), so
# SmartScreen and Smart App Control accept the desktop app (docs/PLAN.md §4.4). Tauri calls it for every file it
# signs: the app, the NSIS installer and its uninstaller (bundle.windows.signCommand, set by desktop-windows.yml).
#
# Needs signtool (Windows SDK), the Artifact Signing dlib (WIN_SIGN_DLIB) and an Azure sign-in it can use: in CI,
# azure/login with GitHub's OIDC token, which the dlib picks up through the Azure CLI.
param([Parameter(Mandatory)][string]$File)
$ErrorActionPreference = 'Stop'

$signtool = Get-ChildItem "${env:ProgramFiles(x86)}\Windows Kits\10\bin\*\x64\signtool.exe" |
  Sort-Object { [version]($_.Directory.Parent.Name) } | Select-Object -Last 1
if (-not $signtool) { throw 'signtool.exe not found (Windows SDK)' }
if (-not $env:WIN_SIGN_DLIB -or -not (Test-Path $env:WIN_SIGN_DLIB)) { throw "WIN_SIGN_DLIB isn't set to the Artifact Signing dlib" }

$metadata = Join-Path ([IO.Path]::GetTempPath()) 'agent-ping-signing.json'
@{
  Endpoint               = 'https://eus.codesigning.azure.net/'
  CodeSigningAccountName = 'SuperbulletAI-sgining'
  CertificateProfileName = 'AgentPing'
  # Only the Azure CLI sign-in azure/login made; the others just slow each file down timing out.
  ExcludeCredentials     = @('EnvironmentCredential', 'ManagedIdentityCredential', 'WorkloadIdentityCredential',
    'SharedTokenCacheCredential', 'VisualStudioCredential', 'VisualStudioCodeCredential', 'AzurePowerShellCredential',
    'AzureDeveloperCliCredential', 'InteractiveBrowserCredential')
} | ConvertTo-Json | Set-Content -Encoding utf8 $metadata

& $signtool.FullName sign /v /fd SHA256 /tr http://timestamp.acs.microsoft.com /td SHA256 `
  /dlib $env:WIN_SIGN_DLIB /dmdf $metadata $File
if ($LASTEXITCODE) { throw "signtool failed on $File ($LASTEXITCODE)" }
