param(
    [string]$Path = (Join-Path $PSScriptRoot 'Turing35NeonStableV56.exe'),
    [string]$Subject = 'CN=Altersam Turing 3.5 Neon',
    [switch]$Trust   # only with administrator rights: adds the certificate to Trusted Publishers
)

$ErrorActionPreference = 'Stop'

if (-not (Test-Path $Path)) { throw "File not found: $Path" }

# Reuse the certificate created earlier, so the signature stays the same after rebuilds.
$cert = Get-ChildItem Cert:\CurrentUser\My -CodeSigningCert |
    Where-Object { $_.Subject -eq $Subject -and $_.HasPrivateKey -and $_.NotAfter -gt (Get-Date) } |
    Sort-Object NotAfter -Descending |
    Select-Object -First 1

if (-not $cert) {
    $cert = New-SelfSignedCertificate `
        -Type Custom `
        -Subject $Subject `
        -KeyAlgorithm RSA `
        -KeyLength 2048 `
        -HashAlgorithm SHA256 `
        -KeyUsage DigitalSignature `
        -TextExtension @('2.5.29.37={text}1.3.6.1.5.5.7.3.3') `
        -CertStoreLocation Cert:\CurrentUser\My `
        -NotAfter (Get-Date).AddYears(5)
    Write-Host "Created code-signing certificate: $($cert.Thumbprint)"
} else {
    Write-Host "Using existing certificate: $($cert.Thumbprint)"
}

$result = Set-AuthenticodeSignature -FilePath $Path -Certificate $cert -HashAlgorithm SHA256 -TimestampServer 'http://timestamp.digicert.com'
if ($result.Status -ne 'Valid') {
    Write-Warning "Signature status: $($result.Status) - $($result.StatusMessage)"
} else {
    Write-Host "Signed: $Path"
}

$sig = Get-AuthenticodeSignature -FilePath $Path
if ($sig.SignerCertificate.Thumbprint -ne $cert.Thumbprint -or
    -not $sig.TimeStamperCertificate -or $sig.Status -eq 'HashMismatch') {
    throw 'The output does not have the requested timestamped signature.'
}
Write-Host "Status : $($sig.Status)"
Write-Host "Signer : $($sig.SignerCertificate.Subject)"

if ($Trust) {
    $isAdmin = ([Security.Principal.WindowsPrincipal][Security.Principal.WindowsIdentity]::GetCurrent()).IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)
    if (-not $isAdmin) { throw 'Trusting the certificate requires an elevated PowerShell (Run as administrator).' }
    $store = New-Object System.Security.Cryptography.X509Certificates.X509Store('TrustedPublisher', 'LocalMachine')
    $store.Open('ReadWrite')
    $store.Add($cert)
    $store.Close()
    Write-Host 'Certificate added to Trusted Publishers (LocalMachine).'
}

# Export the public certificate next to the script so it can be trusted on another PC.
$cer = Join-Path $PSScriptRoot 'Turing35Neon-signing.cer'
Export-Certificate -Cert $cert -FilePath $cer | Out-Null
Write-Host "Public certificate: $cer"
