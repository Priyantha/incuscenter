# Contributing to IncusCenter

Thank you for your interest in contributing to IncusCenter!

## Development Setup

1. **Backend (Go 1.26+):**
   ```bash
   go test -v ./...
   go run ./cmd/incuscenter --listen 127.0.0.1:8080 --db ./data/dev.db --dev-origin http://localhost:5173
   ```

2. **Frontend (React + TypeScript + Vite):**
   ```bash
   cd frontend
   npm ci
   npm run dev
   ```

## Guidelines

- **No dummy/mock UI features:** Every UI control must be backed by a real Incus 7.x or protocol-native API integration.
- **Security first:** Never log credentials, private keys, or secrets. Store all sensitive credentials encrypted via `internal/crypto` (`Vault`, AES-256-GCM).
- **Tests & Build:** Ensure `go test ./...` and `cd frontend && npm run build` pass cleanly before opening a pull request.
- **License:** By submitting a contribution, you agree that your contribution will be licensed under the Apache License, Version 2.0.
