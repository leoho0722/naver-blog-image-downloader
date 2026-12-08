## MODIFIED Requirements

### Requirement: Vite project initialization with React 19 and TypeScript

The web app SHALL be a Vite project at `apps/web/` using React 19, TypeScript, and SWC for compilation. The project SHALL include `vite.config.ts`, `tsconfig.json`, `tsconfig.app.json`, and `index.html` as the entry point. Local development SHALL serve the application at `http://localhost:4173`, the only local origin that the test API allows, by running the dev server with `--port 4173 --strictPort`, so that the dev server fails instead of moving to another port when port 4173 is already taken at the address it binds. Because `--strictPort` only detects a conflict at that address, local development SHALL stop any other server that answers `localhost:4173` (such as the local preview container) before starting the dev server.

#### Scenario: Development server starts successfully

- **WHEN** `pnpm dev --port 4173 --strictPort` is run in `apps/web/`
- **THEN** Vite dev server starts and serves the application at `http://localhost:4173`

#### Scenario: Development server refuses a taken port

- **WHEN** `pnpm dev --port 4173 --strictPort` is run in `apps/web/` while another process already listens on port 4173 at the same address that the dev server binds for `localhost`
- **THEN** Vite exits with an error instead of serving the application on a different port

#### Scenario: Production build produces static files

- **WHEN** `pnpm build` is run in `apps/web/`
- **THEN** static files are generated in `apps/web/dist/`
