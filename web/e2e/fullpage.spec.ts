import { test, expect } from './fixtures';
import { expectProjectSelected, selectProjectViaDropdown } from './helpers';
import { seedProject, seedTask, getTask, postComment, relateTask, setNotes, attachArtifact } from './seed';

// Full-page task view (/tasks/<id>) — Rävn task 01M47MWHWW0M1Q3WZYFGFHXTYZ.
// Self-contained like the other specs: ephemeral ravn-server on a random high
// port (never :8080) with a temp DB, serving the pre-built web/dist. The server
// serves index.html for /tasks/<id> via its SPA fallback, so these are REAL
// deep links end to end.

const MOBILE_VIEWPORT = { width: 375, height: 812 };


