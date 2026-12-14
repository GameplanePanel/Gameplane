# Dashboard dependency update for DOMPurify advisories

The dashboard's npm dependencies now resolve the `dompurify` package to 3.5.1, which clears two `SAFE_FOR_TEMPLATES` sanitizer advisories (GHSA-hrxw-jjj6-2g2j, GHSA-qm7q-q8h9-jg8q) reported by dependency scanners. The code editor (Monaco) still ships its own bundled DOMPurify 3.4.17, which never enables `SAFE_FOR_TEMPLATES`, so no install was exposed. No action is needed beyond upgrading. [PR #1289](https://github.com/GameplanePanel/Gameplane/pull/1289)
