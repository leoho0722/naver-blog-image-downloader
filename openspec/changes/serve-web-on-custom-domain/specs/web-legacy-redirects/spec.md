## MODIFIED Requirements

### Requirement: SPA fallback for direct URL entry on GitHub Pages

The `deploy-pages.yml` workflow SHALL copy `apps/web/dist/index.html` to `404.html` in the Pages artifact. When GitHub Pages receives a request for any path not matching a static file, it SHALL respond with `404.html` (which is the SPA entry), allowing React Router to take over client-side and render the matching route (including legacy redirects). Users SHALL NOT see GitHub Pages' default 404 page for any path handled by the SPA.

#### Scenario: Direct URL for a legacy intro path triggers redirect

- **WHEN** a user opens `https://naver-blog.leoho.app/intro/mobile` directly (not via in-app navigation)
- **THEN** GitHub Pages serves `404.html` (the SPA entry), the SPA loads, React Router matches the `/intro/mobile` redirect route, the URL is replaced with `/`, and `LandingPage` renders; the user does NOT see GitHub's default 404 page

#### Scenario: Direct URL for legacy /web/app triggers redirect

- **WHEN** a user opens `https://naver-blog.leoho.app/web/app` directly
- **THEN** GitHub Pages serves `404.html`, the SPA loads, React Router matches the `/web/app` route and `<Navigate replace to="/app" />` redirects the URL to `/app`, and `HomePage` renders

#### Scenario: Unknown path renders custom NotFoundPage

- **WHEN** a user opens `https://naver-blog.leoho.app/nonexistent` directly
- **THEN** GitHub Pages serves `404.html`, the SPA loads, React Router matches the `*` catch-all, and the custom `NotFoundPage` renders within `PublicLayout`; the user does NOT see GitHub's default 404 page
