docker compose up -d postgres
if ($LASTEXITCODE -ne 0) { throw "docker compose failed" }
$ready = $false
for ($i = 0; $i -lt 30; $i++) {
    docker compose exec -T postgres pg_isready -U inrealm -d inrealm
    if ($LASTEXITCODE -eq 0) { $ready = $true; break }
    Start-Sleep -Seconds 1
}
if (-not $ready) { throw "PostgreSQL did not become ready within 30 seconds" }
if (-not $env:DATABASE_URL) { $env:DATABASE_URL = "postgres://inrealm:inrealm-local@localhost:5432/inrealm?sslmode=disable" }
if (-not $env:INREALM_DEV_AUTH) { $env:INREALM_DEV_AUTH = "true" }
if (-not $env:INREALM_HTTP_ADDR) { $env:INREALM_HTTP_ADDR = "127.0.0.1:8080" }
go run ./cmd/inrealm
