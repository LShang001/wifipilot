go vet ./...
go test ./internal/... ./cmd/...
New-Item -ItemType Directory -Force -Path out | Out-Null
$ver = "v0.3.0".TrimStart('v')
$exe = "out/wifipilot-cli-v0.3.0-windows-amd64.exe"
go build -ldflags "-X main.version=$ver" -o $exe ./cmd/wifipilot
$got = (& "./$exe" --version).Trim()
if ($got -ne $ver) { throw "命令行版自报版本 '$got'，与 tag '$ver' 不一致" }
Get-Item out\*.exe | Select-Object Name, Length

