# Build badcrab.exe on Windows (requires Go 1.24+)
$env:CGO_ENABLED = "0"
go build -ldflags "-s -w" -o badcrab.exe ./cmd/badcrab
if ($LASTEXITCODE -eq 0) { Write-Host "built badcrab.exe" }
