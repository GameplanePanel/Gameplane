# Dashboard dependency update for DOMPurify advisories

The dashboard's build now resolves DOMPurify 3.5.1, which fixes two `SAFE_FOR_TEMPLATES` sanitizer bypasses (GHSA-hrxw-jjj6-2g2j, GHSA-qm7q-q8h9-jg8q). Gameplane never used that option, so no install was exposed. No action is needed beyond upgrading. [PR #1289](https://github.com/GameplanePanel/Gameplane/pull/1289)
