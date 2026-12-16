---
title: Agency
description: Define workflows for coding agents in YAML. Agency runs checks and coordinates reviews in a Git worktree for each ticket.
layout: hextra-home
# Every page uses the docs layout, so the sidebar shows the whole site.
cascade:
  type: docs
---
<div class="agency-home">
<section class="intro">
<div>
<a class="source" href="https://github.com/jakubdyszkiewicz/agency">Open source · Apache-2.0 ↗</a>
<h1>Workflows for<br>coding agents<span>.</span></h1>
<p>Define your stages in YAML. Agency gives each ticket a Git worktree, runs your checks, and hands the work to the next agent through Paseo.</p>
<div class="actions">
<a href="/getting-started/">Get started →</a>
<a href="/concepts/">How it works</a>
</div>
</div>
<img src="/images/hero.svg" width="510" height="360" alt="Ticket #12 has passed implementation and tests. Review is in progress." />
</section>
<section class="quick">
<header><h2>Start a local server</h2><a href="/installation/">Install Agency ↗</a></header>
<p>With the Agency CLI installed, run these commands in the directory where you want to keep <code>agency.db</code>.</p>

```sh
export AGENCY_SIGNING_KEY="$(openssl rand -hex 32)"
agency serve
```

<p>Save the signing key securely. Use the same key in a second terminal to <a href="/getting-started/#start-the-server">issue a token and create your first ticket</a>.</p>
</section>
<section class="topics">
<h2>Explore the docs</h2>
<div>
<a href="/reference/project-yaml/">Project YAML</a>
<a href="/guides/workflows/">Workflows</a>
<a href="/guides/ui/">Paseo UI</a>
<a href="/guides/pull-requests/">Pull requests</a>
<a href="/reference/cli/">CLI reference</a>
<a href="/reference/api/">HTTP API</a>
</div>
</section>
</div>
