# DevOps Showcase: a status page shipped with GitOps

A small, real, running system that shows how I build and run infrastructure:
code goes in, tests run, a signed image is built for two CPU types, and
Argo CD rolls it out to Kubernetes, with monitoring anyone can look at.

| What | Where |
|---|---|
| Live app | **https://showcase.dailybudget.dpdns.org** |
| Live metrics (read-only Grafana) | **https://grafana-showcase.dailybudget.dpdns.org** |
| Pipeline runs | [Actions tab](https://github.com/123yogin/devops-showcase/actions) |
| Deploy history | [commits starting with `deploy:`](https://github.com/123yogin/devops-showcase/commits/main/deploy/overlays/vm/kustomization.yaml) |
| Image | `ghcr.io/123yogin/devops-showcase` (linux/amd64 + linux/arm64, signed) |

> The final address will be **yoginparmar.dpdns.org**. Until that domain is
> registered, the system runs on the subdomains above.

## What it is

The app is a tiny status page written in Go (standard library only, no
third-party packages). Every 30 seconds it checks a few public websites and shows:

- whether each one is up, how fast it answered, and its uptime
- its own version, the Git commit it was built from, and when it was deployed

It also exposes Prometheus metrics, health checks (`/healthz`, `/readyz`) and a
JSON API (`/api/status`, `/version`).

The app is deliberately small. The point of the repo is everything around it:
the pipeline, the cluster, the security defaults, the monitoring and the limits.

![The live status page](docs/screenshots/app.png)

The public Grafana dashboard: site uptime and response times, requests,
pod CPU and memory, Argo CD sync status, and the history of every deploy.

![Live Grafana dashboard](docs/screenshots/grafana.png)

## Architecture

```mermaid
flowchart LR
  dev[Developer<br/>git push] --> gh[GitHub repo]
  subgraph CI[GitHub Actions]
    t[Lint, tests,<br/>vuln scan,<br/>manifest check] --> b[Build amd64 + arm64<br/>SBOM + provenance]
    b --> s[Sign image<br/>Sigstore keyless]
    s --> c[Commit new tag<br/>to deploy/overlays/vm]
  end
  gh --> t
  b --> ghcr[(GHCR<br/>container registry)]
  c --> gh

  subgraph VM[Oracle Cloud ARM VM, Ubuntu 24.04]
    subgraph K3S[k3s single-node cluster, hard-capped]
      argo[Argo CD core] -->|pulls Git every 60s| gh
      argo -->|applies| app[statuspage pod]
      argo -->|applies| mon[Prometheus + Grafana]
      app -.->|pulls image| ghcr
      mon -->|scrapes| app
      mon -->|scrapes| argo
    end
    cf[cloudflared<br/>outbound-only tunnel] --> app
    cf --> mon
  end

  user[Visitor] -->|HTTPS| edge[Cloudflare edge] --> cf
```

There are **no open inbound ports** for any of this on the VM. The Cloudflare
Tunnel dials out to Cloudflare, and Cloudflare sends visitors back down that
connection. The Kubernetes services are internal-only (ClusterIP).

## How a change reaches production (GitOps)

```mermaid
sequenceDiagram
  autonumber
  participant D as Developer
  participant G as GitHub
  participant A as GitHub Actions
  participant R as GHCR
  participant C as Argo CD (in cluster)
  participant K as Kubernetes
  D->>G: push to main
  G->>A: start workflow
  A->>A: lint, test (race detector), govulncheck, kubeconform
  A->>R: push image 1.0.N (amd64 + arm64), SBOM, provenance
  A->>R: sign image digest (Sigstore, OIDC, no stored keys)
  A->>G: commit "deploy: statuspage 1.0.N" (tag + digest)
  C->>G: notice the new commit (polls every 60s)
  C->>K: apply the new Deployment
  K->>K: start new pod, wait until Ready, then stop old pod
```

- **Git is the source of truth.** The cluster runs exactly what is in
  `deploy/overlays/vm`. Argo CD has `selfHeal` on: if someone changes something
  by hand with `kubectl`, it is put back. `prune` is on: delete a file in Git
  and the resource is removed.
- **Every deploy is a commit.** History, review and rollback are just Git:
  reverting the `deploy:` commit rolls back the app.
- **The image is pinned by digest**, not only by tag, so what runs cannot be
  silently swapped.
- **Zero-downtime rollouts.** `maxUnavailable: 0` plus a readiness check
  means the old version keeps serving until the new one is ready.
- **The cluster pulls; CI never pushes into it.** GitHub Actions holds no
  cluster credentials at all.

## CI/CD in detail

Workflow: [`.github/workflows/ci.yml`](.github/workflows/ci.yml)

| Job | Runs on | What it does |
|---|---|---|
| Lint, test, scan | every PR and push | `golangci-lint` (incl. `gosec`), `go test -race` with coverage, `govulncheck`, `kubeconform` on all Kubernetes and Argo CD manifests |
| Build | every PR and push | multi-arch build with Buildx (Go cross-compiles natively, no slow emulation), SBOM and max-level provenance, layer cache. On `main`: push to GHCR and sign with cosign |
| Update GitOps manifest | push to `main` | writes the new tag and digest into `deploy/overlays/vm/kustomization.yaml` and commits it |

The gate is real: one push (run #8) carried a broken Kubernetes file. The
manifest check failed in seconds, nothing was built or deployed, and the
running version kept serving until the fix landed (see the failed run in the
Actions history).

## Security choices

- **No long-lived secrets in CI.** The only credential is the per-run
  `GITHUB_TOKEN`; image signing uses a short-lived OIDC token (Sigstore keyless).
- **Least privilege everywhere.** The workflow starts with `permissions: {}`;
  each job asks only for what it needs (`packages: write` only for build,
  `contents: write` only for the manifest commit).
- **Actions pinned to full commit SHAs**, so a moved tag upstream cannot change
  what runs.
- **Container:** distroless base (no shell, no package manager), runs as a
  non-root user, read-only filesystem, all Linux capabilities dropped,
  seccomp on, no Kubernetes API token mounted. Base images pinned by digest.
- **Namespace enforces the Kubernetes "restricted" Pod Security Standard.**
- **NetworkPolicy:** default-deny; the app may only receive HTTP on 8080 and
  only make DNS and web requests out.
- **Argo CD projects** limit what each app may deploy and where (the app can
  only touch its own namespace).
- **Argo CD runs in "core" mode:** no web UI or API exposed, nothing to log in to.
- **Grafana is public but read-only:** anonymous Viewer role, login form off,
  basic auth off, Explore off, snapshots off, alerting UI off. Login, admin,
  editor and user-management URLs and APIs are also blocked at the tunnel, as
  is Grafana's own internal /metrics. The admin password is random and kept off Git.
- **Secrets encrypted at rest** in the cluster datastore; kubeconfig readable
  only by its owner (0600).
- **Security headers** on the app (strict CSP, no framing, nosniff).
- **Supply chain:** each image ships with an SBOM and build provenance, and
  its signature can be checked by anyone:
  `cosign verify ghcr.io/123yogin/devops-showcase:<version> --certificate-identity-regexp 'https://github.com/123yogin/devops-showcase/.*' --certificate-oidc-issuer https://token.actions.githubusercontent.com`

## Resource limits (sharing a server safely)

This cluster shares a 4-core / 24 GB VM with other jobs that must never slow
down. So the limits are enforced by the Linux kernel, not just by good manners:

| Layer | Hard limit | How |
|---|---|---|
| k3s itself (API server, containerd) | 1 CPU core, 4 GB RAM | systemd drop-in on `k3s.service` (`CPUQuota=100%`, `MemoryMax=4G`) |
| All pods together | 1 CPU core, ~3.4 GB RAM | `kubepods.slice` CPU quota + kubelet node-allocatable enforcement |
| Each pod | its own CPU/memory limits | e.g. the app: 0.1 core, 64 MiB |
| Tunnel | 0.25 core, 256 MB | systemd limits on `cloudflared-showcase.service` |

Unused parts are switched off: no Traefik, no ServiceLB, no Alertmanager, no
Argo CD UI/Dex/ApplicationSets, no default Grafana dashboards. Prometheus keeps
7 days or 1.5 GB of data, whichever comes first.

![Argo CD: the app synced from Git](docs/screenshots/argocd.png)

*Argo CD UI opened privately on the server with `argocd admin dashboard`
(it is not published to the internet).*

## Repository layout

```
cmd/statuspage/          app entry point
internal/checker/        URL checks + uptime history (with tests)
internal/web/            HTML page, JSON API, health checks, metrics (with tests)
Dockerfile               multi-arch, distroless, non-root
deploy/base/             Kubernetes manifests (Kustomize)
deploy/overlays/vm/      the environment; CI bumps the image here
argocd/root.yaml         app-of-apps, the only thing applied by hand
argocd/apps/             Argo CD projects and applications
platform/monitoring/     kube-prometheus-stack values (trimmed)
platform/dashboards/     the public Grafana dashboard, as code
platform/k3s/            k3s config, systemd limits, firewall rules
platform/cloudflared/    tunnel config and hardened systemd unit
platform/bootstrap.sh    one-time setup of a fresh VM
```

## How I'd run your infrastructure

The same way, scaled to what you need:

1. **Everything in Git.** Servers, clusters, dashboards and app config are
   code, reviewed in pull requests. No "someone clicked something in a console".
2. **One pipeline for every change.** Tests and security scans on every pull
   request; merges to main deploy automatically; every deploy is traceable to a commit.
3. **GitOps for deploys.** The cluster pulls from Git, so CI never needs
   production credentials, drift gets corrected, and rollback is `git revert`.
4. **Secure by default.** Least-privilege tokens, no long-lived keys, pinned
   dependencies, non-root containers, network policies, nothing exposed that
   doesn't need to be.
5. **Monitoring from day one.** Health checks, metrics and a dashboard you
   can actually read, so problems are seen before customers report them.
6. **Costs and limits under control.** Right-sized resources and hard caps,
   so one service can't take down the rest.
7. **Written down.** A README like this one, so your team can run it without me.

For a client this might be EKS/GKE/AKS instead of k3s, Terraform for the cloud
resources, and Alertmanager or PagerDuty for alerts. The approach stays the same.

## Run it locally

```bash
go test ./...
go run ./cmd/statuspage          # http://localhost:8080
# or
docker build -t statuspage . && docker run -p 8080:8080 statuspage
```

Settings (environment variables): `TARGETS` (comma-separated URLs),
`CHECK_INTERVAL` (default `30s`), `PORT` (default `8080`).

---

Built and run by **Yogin Parmar**.
