# Ticket snapshots

These YAML files are proposed readable views of server-side ticket data. They are not an agreed API schema, persisted YAML files, or `awf apply` resources.

- `feature.yaml`: a feature in Implement with an accepted design, a submitted code revision, passing unit tests, and a running implementation review. It uses the feature workflow in `../awf-workflow.yaml`.
- `bug.yaml`: a bug in Root Cause with accepted reproduction evidence and a review requesting corrections. Its bugfix workflow is illustrative and has not yet been added to the workflow example.

Core ticket fields are followed by ownership and repository context. Earlier accepted artifacts and transition requests are expanded inline so their relationships can be discussed. A real API might expose requests, checks, findings, uploads, and events separately and include references in the ticket response.

Artifact declarations in workflow configuration describe requirements. Artifact entries in a transition request are concrete immutable references: commit/path, base-to-commit change, or upload ID/digest. Results under `verification` are written by awf, not supplied as authoritative verdicts by the worker. Upload metadata is resolved and verified by awf.

The repeated commit fields deliberately make every reference visible. A finalized API could keep one commit at submission level and derive per-artifact references from it; inconsistent references must be rejected.

History and telemetry are required but not modeled comprehensively here. These are illustrative snapshots, not an assertion that these nested lists are the storage design. SQLite could use relational tables, JSON documents, or a combination; that choice remains open.
