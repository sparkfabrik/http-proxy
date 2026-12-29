# Spark HTTP Proxy

[![GitHub Container Registry](https://img.shields.io/badge/ghcr.io-sparkfabrik%2Fhttp--proxy-blue)](https://ghcr.io/sparkfabrik/http-proxy)
[![CI Pipeline](https://github.com/sparkfabrik/http-proxy/actions/workflows/ci.yml/badge.svg)](https://github.com/sparkfabrik/http-proxy/actions/workflows/ci.yml)
[![Ask DeepWiki](https://deepwiki.com/badge.svg)](https://deepwiki.com/sparkfabrik/http-proxy)

**Automatic HTTP routing for Docker containers** — A Traefik-based proxy that gives your containers clean domain names like `myapp.local` instead of dealing with `localhost:8080` port chaos.

Simply add `VIRTUAL_HOST=myapp.local` to any container or use native Traefik labels, and your applications become accessible with both HTTP and HTTPS automatically. No port management, no `/etc/hosts` editing, no hunting for the right port number. **Only explicitly configured containers are exposed**, keeping your development environment secure by default.

> **Using an AI coding agent?** There is a `spark-http-proxy` agent skill that
> teaches agents to expose containers, generate certificates, configure DNS, and
> troubleshoot routing with this proxy:
> [sparkfabrik/sf-agents-harness → skills/system/spark-http-proxy](https://github.com/sparkfabrik/sf-agents-harness/tree/main/skills/system/spark-http-proxy).

## Table of Contents

- [Features](#features)
- [Quick Start](#quick-start)
  - [Optional Commands](#optional-commands)
- [Container Configuration](#container-configuration)
  - [Supported Patterns](#supported-patterns)
  - [Sharing one domain with VIRTUAL_PATH](#sharing-one-domain-with-virtual_path)
- [Container Management](#container-management)
- [Network Management](#network-management)
- [DNS Server](#dns-server)
  - [DNS Configuration](#dns-configuration)
  - [DNS Usage Patterns](#dns-usage-patterns)
    - [TLD Support (Recommended)](#tld-support-recommended)
    - [Multiple TLDs](#multiple-tlds)
    - [Specific Domains](#specific-domains)
- [Advanced Configuration with Traefik Labels](#advanced-configuration-with-traefik-labels)
  - [Basic Traefik Labels Example](#basic-traefik-labels-example)
  - [Traefik Labels Breakdown](#traefik-labels-breakdown)
  - [Understanding Traefik Core Concepts](#understanding-traefik-core-concepts)
    - [Entrypoints - The "Front Door"](#entrypoints---the-front-door)
    - [Load Balancer - The "Traffic Director"](#load-balancer---the-traffic-director)
    - [The Complete Flow](#the-complete-flow)
    - [Advanced Load Balancer Features](#advanced-load-balancer-features)
    - [Why This Architecture Matters](#why-this-architecture-matters)
- [HTTPS Support](#https-support)
  - [Automatic HTTP and HTTPS Routes](#automatic-http-and-https-routes)
  - [Self-Signed Certificates](#self-signed-certificates)
  - [Trusted Local Certificates with mkcert](#trusted-local-certificates-with-mkcert)
    - [Listing, Describing and Removing Certificates](#listing-describing-and-removing-certificates)
    - [Manual Certificate Generation (Alternative)](#manual-certificate-generation-alternative)
    - [Start the proxy](#start-the-proxy)
    - [How Certificate Matching Works](#how-certificate-matching-works)
  - [Using Traefik Labels Instead of VIRTUAL_HOST](#using-traefik-labels-instead-of-virtual_host)
- [Dinghy Layer Compatibility](#dinghy-layer-compatibility)
  - [Supported Environment Variables](#supported-environment-variables)
  - [Borrowed from nginx-proxy](#borrowed-from-nginx-proxy)
  - [Migration Notes](#migration-notes)
- [DNS Server](#dns-server-1)
  - [DNS Configuration](#dns-configuration-1)
  - [DNS Usage Patterns](#dns-usage-patterns-1)
    - [TLD Support (Recommended)](#tld-support-recommended-1)
    - [Multiple TLDs](#multiple-tlds-1)
    - [Specific Domains](#specific-domains-1)
  - [System DNS Configuration](#system-dns-configuration)
    - [Linux (systemd-resolved)](#linux-systemd-resolved)
    - [macOS](#macos)
    - [Manual Testing](#manual-testing)
- [Peer routing](#peer-routing)
  - [How it works](#how-it-works)
  - [What the proxy trusts](#what-the-proxy-trusts)
  - [Enable and manage peer routing](#enable-and-manage-peer-routing)
  - [Settings](#settings)
  - [What enabling it exposes](#what-enabling-it-exposes)
- [Metrics & Monitoring](#metrics--monitoring)
  - [Grafana Dashboard](#grafana-dashboard)
  - [Traefik Dashboard](#traefik-dashboard)

## Features

- 🚀 **Automatic Container Discovery** - Zero-configuration HTTP routing for containers with `VIRTUAL_HOST` environment variables or Traefik labels
- 🌐 **Built-in DNS Server** - Resolves custom domains (`.loc`, `.dev`, etc.) to localhost, eliminating manual `/etc/hosts` editing
- 🌍 **Dynamic Network Management** - Automatically joins Docker networks containing manageable containers for seamless routing
- 🔐 **Automatic HTTPS Support** - Provides both HTTP and HTTPS routes with auto-generated certificates and mkcert integration for trusted local certificates
- 🕸️ **Peer routing.** Reach containers on your other machines over Tailscale or NetBird.
- 📊 **Monitoring Ready** - Optional Prometheus metrics and Grafana dashboards for traffic monitoring and performance analysis

> **Note**: We thank the [codekitchen/dinghy-http-proxy](https://github.com/codekitchen/dinghy-http-proxy) project for the inspiration and for serving us well over the years. Spark HTTP Proxy includes a compatibility layer that supports the `VIRTUAL_HOST` and `VIRTUAL_PORT` environment variables from the original project, while providing enhanced functionality for broader use cases and improved maintainability.

## Quick Start

```bash
# Install Spark HTTP Proxy
mkdir -p ${HOME}/.local/spark/http-proxy
git clone git@github.com:sparkfabrik/http-proxy.git ${HOME}/.local/spark/http-proxy/src
sudo ln -s ${HOME}/.local/spark/http-proxy/src/bin/spark-http-proxy /usr/local/bin/spark-http-proxy
sudo chmod +x /usr/local/bin/spark-http-proxy
spark-http-proxy install-completion

# Or alternatively if you like to live on the edge.
bash <(curl -fsSL https://raw.githubusercontent.com/sparkfabrik/http-proxy/main/bin/install.sh)

# Start the HTTP proxy
spark-http-proxy start

# Generate trusted SSL certificates
# Option 1: Wildcard certificate (covers nginx.spark.loc, api.spark.loc, etc.)
spark-http-proxy certs generate "*.spark.loc"

# Option 2: Specific certificate (covers only nginx.spark.loc)
spark-http-proxy certs generate "nginx.spark.loc"

# Run an nginx container
docker run -d -e VIRTUAL_HOST=nginx.spark.loc nginx

# Access your app with HTTPS
curl https://nginx.spark.loc
```

**That's it!** 🎉 Your nginx container is now accessible at `https://nginx.spark.loc` with a trusted certificate.

### Certificate Generation

When generating certificates, you can choose between specific domains or wildcards:

- **Specific certificate**: `spark-http-proxy certs generate "nginx.spark.loc"` - covers only `nginx.spark.loc`
- **Wildcard certificate**: `spark-http-proxy certs generate "*.spark.loc"` - covers `nginx.spark.loc`, `api.spark.loc`, etc.

**⚠️ Important**: Wildcard certificates have nesting limitations. A certificate for `*.spark.loc` will NOT work for nested domains like `test.foo.spark.loc`. To match nested domains, you need to generate a more specific wildcard like `*.foo.spark.loc`.

### What is being served

`hosts` answers three questions at once: which hostnames this proxy serves, which
machine serves each, and for containers on this machine, which directory they run
from.

```console
$ spark-http-proxy hosts
HOSTNAME                               MACHINE   CONTAINER              DIRECTORY
graphile-poc.githuman.sparkfabrik.loc  local     githuman-graphile-poc  ~/webapps/graphile-poc
pg-workflows.githuman.sparkfabrik.loc  local     githuman-pg-workflows  ~/webapps/pg-workflows
macos.test.spark.loc                   Mac-Test  -                      -
```

`hosts describe <hostname>` reads the container behind one hostname live from
Docker and the proxy, so it answers "what is this container" without a
`docker inspect` by hand:

```console
$ spark-http-proxy hosts describe sparkdock.githuman.sparkfabrik.loc
sparkdock.githuman.sparkfabrik.loc
  container      githuman-sparkdock
  image          node:lts
  status         running, up 29 hours
  directory      ~/webapps/sparkfabrik/agents/tailcat-use-cases/sparkdock
  routed by      VIRTUAL_HOST, port 3847
  backend        http://172.17.0.3:3847
  network        bridge
  reachable      200
  mounts         ~/webapps/sparkfabrik/agents/tailcat-use-cases/sparkdock -> same path (rw)
                 githuman-npm-cache -> /cache/npm (rw)
                 githuman-data -> /data/githuman (rw)
  command        docker-entrypoint.sh bash -c npx githuman@0.9.0 serve --host 0.0.0.0 --auth <redacted>
```

The port and backend are what Traefik routes to, read from its API, so they are
right for `VIRTUAL_HOST` and for native `traefik.*` labels alike. `reachable` is
the HTTP status of a request sent through the proxy with that `Host` header,
which is the path a browser takes; on Docker Desktop the container's own address
is inside the VM and would not answer from the host. Secrets in the command line
are redacted by flag name (`--auth`, `--token`, `--password` and similar, bare or
`--flag=value`), by assignment name (`*_TOKEN=`, `*_SECRET=`, ...) and in URL
userinfo. A value passed some other way is printed as is.

A remote host shows the machine and no directory: local paths are not published
to peers. A record whose container Docker no longer has is reported as
such and the command fails. `hosts --json` prints the local records as JSON. Hostnames served by other machines are not in it; `peers status --json` carries those.

Directories come from the compose working directory, or the first bind mount for a
container started with `docker run`.

If the services image predates this command it writes no record, and `hosts` says so
and names `upgrade` rather than reporting that nothing is served.

### Optional Commands

```bash
# Configure system DNS (eliminates need for manual /etc/hosts editing)
spark-http-proxy configure-dns

# View service status and peer forwarding
spark-http-proxy status

# Include the Compose container table
spark-http-proxy status --verbose

# Start with monitoring (Prometheus + Grafana)
spark-http-proxy start-with-metrics
```

For more examples and advanced configurations, check the `examples/` directory.

## Container Configuration

**Important**: Only containers with explicit configuration are automatically managed by the proxy. Containers without `VIRTUAL_HOST` environment variables or `traefik.*` labels are ignored to ensure security and prevent unintended exposure.

### Advanced Configuration Examples

For more complex scenarios beyond the Quick Start examples:

```yaml
# docker-compose.yml
services:
  myapp:
    image: nginx:alpine
    environment:
      - VIRTUAL_HOST=myapp.local # Required: your custom domain
      - VIRTUAL_PORT=8080 # Optional: defaults to exposed port or 80
      - VIRTUAL_PATH=/api # Optional: mount under a path of VIRTUAL_HOST
    expose:
      - "8080"
```

### Supported Patterns

`VIRTUAL_HOST` accepts several forms:

- **Single domain**: `VIRTUAL_HOST=myapp.local`
- **Multiple domains**: `VIRTUAL_HOST=app.local,api.local`
- **Wildcards**: `VIRTUAL_HOST=*.myapp.local`
- **Regex patterns**: `VIRTUAL_HOST=~^api\\..*\\.local$`

`VIRTUAL_PATH` is a separate variable, not another host form. It mounts the
container under a path of the hostname `VIRTUAL_HOST` names, so two containers
can share one domain.

### Sharing one domain with VIRTUAL_PATH

A browser-served frontend and its API often need to be on one origin: same
domain, so no CORS, no preflight, and one certificate. Point both containers at
the same `VIRTUAL_HOST` and give the second a `VIRTUAL_PATH`:

```yaml
# docker-compose.yml
services:
  frontend:
    image: node:22-alpine
    environment:
      - VIRTUAL_HOST=myapp.local
      - VIRTUAL_PORT=5173

  api:
    image: node:22-alpine
    environment:
      - VIRTUAL_HOST=myapp.local # the same domain
      - VIRTUAL_PATH=/api # mounted under it
      - VIRTUAL_PORT=3000
```

`http://myapp.local/` reaches the frontend and `http://myapp.local/api/...`
reaches the API, so the page can call `/api/...` with no host in front of it.

What to know before using it:

- **`/api` matches `/api` and everything under it, never `/api-docs`.** Matching
  is by path segment, so a mount cannot capture a sibling that merely starts
  with the same characters.
- **Nothing is stripped.** The API receives `/api/users`, not `/users`, so it
  has to serve the prefix itself. `VIRTUAL_DEST` is not supported.
- **A certificate covers the hostname**, so a mounted path needs none of its
  own and is served by the certificate of the domain it sits on.
- **`VIRTUAL_PORT` belongs to the container.** Each container has its own,
  independently of the others sharing the domain.
- **`VIRTUAL_PATH` applies to every domain the container names.** With
  `VIRTUAL_HOST=a.local,b.local` the container is mounted at that path on both.
- **A `traefik.*` label disables both variables.** A container carrying any
  `traefik.` label is handled by Traefik's Docker provider instead, so its
  `VIRTUAL_HOST` and `VIRTUAL_PATH` are ignored entirely.
- **Stopping the mounted container does not produce a 404.** Its routes go with
  it and its paths fall through to whichever container serves the domain, which
  for a dev server usually means a page and a `200`.
- **Changing the value needs the container recreated**, since environment
  variables cannot be changed in place.

## Container Management

The proxy uses **opt-in container discovery** (`exposedByDefault: false`). Only containers with explicit configuration are managed:

- **Dinghy**: Containers with `VIRTUAL_HOST=domain.local` environment variable
- **Traefik**: Containers with labels starting with `traefik.*`

Unmanaged containers are ignored and never exposed.

One-off containers created by `docker compose run` are also ignored, even when they inherit `VIRTUAL_HOST` from the service definition. They are labelled `com.docker.compose.oneoff=True` by Compose, and routing them would let a short-lived container claim the domain of the long-running service. Use `docker compose up` for containers that must be reachable through the proxy.

## Network Management

The proxy automatically joins Docker networks that contain manageable containers, enabling seamless routing without manual network configuration. This process is handled by the `join-networks` service.

📖 **[Detailed Network Joining Flow Documentation](docs/network-joining-flow.md)** - Complete technical documentation with flow diagrams explaining how automatic network discovery and joining works.

## DNS Server

The HTTP proxy includes a **built-in DNS server** that automatically resolves configured domains to localhost, eliminating the need to manually edit `/etc/hosts` or configure system DNS.

### DNS Configuration

The DNS server supports both **Top-Level Domains (TLDs)** and **specific domains**:

```yaml
# docker-compose.yml
services:
  dns:
    environment:
      # Configure which domains to handle (comma-separated)
      - HTTP_PROXY_DNS_TLDS=loc,dev # Handle any *.loc and *.dev domains
      - HTTP_PROXY_DNS_TLDS=spark.loc,api.dev # Handle only specific domains
      - HTTP_PROXY_DNS_TLDS=loc # Handle any *.loc domains (default)

      # Where to resolve domains (default: 127.0.0.1)
      - HTTP_PROXY_DNS_TARGET_IP=127.0.0.1

      # DNS server port (default: 19322)
      - HTTP_PROXY_DNS_PORT=19322
```

### DNS Usage Patterns

#### TLD Support (Recommended)

Configure TLDs to handle any subdomain automatically:

```bash
# Environment: HTTP_PROXY_DNS_TLDS=loc
✅ myapp.loc → 127.0.0.1
✅ api.loc → 127.0.0.1
✅ anything.loc → 127.0.0.1
❌ myapp.dev → Not handled
```

#### Multiple TLDs

Support multiple development TLDs:

```bash
# Environment: HTTP_PROXY_DNS_TLDS=loc,dev,docker
✅ myapp.loc → 127.0.0.1
✅ api.dev → 127.0.0.1
✅ service.docker → 127.0.0.1
```

#### Specific Domains

Handle only specific domains for precise control:

```bash
# Environment: HTTP_PROXY_DNS_TLDS=spark.loc,api.dev
✅ spark.loc → 127.0.0.1
✅ api.dev → 127.0.0.1
❌ other.loc → Not handled
❌ different.dev → Not handled
```

## Advanced Configuration with Traefik Labels

While `VIRTUAL_HOST` environment variables provide simple automatic routing, you can also use **Traefik labels** for more advanced configuration. Both methods work together seamlessly.

### Basic Traefik Labels Example

```yaml
services:
  myapp:
    image: nginx:alpine
    labels:
      # Define the routing rule - which domain/path routes to this service
      - "traefik.http.routers.myapp.rule=Host(`myapp.docker`)"

      # Specify which entrypoint to use (http = port 80)
      - "traefik.http.routers.myapp.entrypoints=http"

      # Set the target port for load balancing
      - "traefik.http.services.myapp.loadbalancer.server.port=80"
```

> **Note**: `traefik.enable=true` is **not required** since auto-discovery is always enabled in this proxy.

### Traefik Labels Breakdown

| Label            | Purpose                                      | Example                                                     |
| ---------------- | -------------------------------------------- | ----------------------------------------------------------- |
| **Router Rule**  | Defines which requests route to this service | `traefik.http.routers.myapp.rule=Host(\`myapp.docker\`)`    |
| **Entrypoints**  | Which proxy port to listen on                | `traefik.http.routers.myapp.entrypoints=http`               |
| **Service Port** | Target port on the container                 | `traefik.http.services.myapp.loadbalancer.server.port=8080` |

### Understanding Traefik Core Concepts

To effectively use Traefik labels, it helps to understand the key concepts:

#### **Entrypoints** - The "Front Door"

An **entrypoint** is where Traefik listens for incoming traffic. Think of it as the "front door" of your proxy.

```yaml
# In our Traefik configuration:
entrypoints:
  http: # ← This is just a custom name! You can call it anything
    address: ":80" # Listen on port 80 for HTTP traffic
  websecure: # ← Another custom name
    address: ":443" # Listen on port 443 for HTTPS traffic (if configured)
  api: # ← You could even call it "api" or "http" or "frontend"
    address: ":8080" # Listen on port 8080
```

**Important**: `http` is just a **custom name** that we chose. You could name your entrypoints anything:

- `http`, `https`, `frontend`, `api`, `public` - whatever makes sense to you!

When you specify `traefik.http.routers.myapp.entrypoints=http`, you're telling Traefik:

> _"Route requests that come through the entrypoint named 'http' (which happens to be port 80) to my application"_

The entrypoint name must match between:

1. **Traefik configuration** (where you define `web: address: ":80"`)
2. **Container labels** (where you reference `entrypoints=web`)

#### **Load Balancer** - The "Traffic Director"

The **load balancer** determines how traffic gets distributed to your actual application containers.

```yaml
# This label creates a load balancer configuration:
- "traefik.http.services.myapp.loadbalancer.server.port=8080"
```

This tells Traefik:

> _"When routing to this service, send traffic to port 8080 on the container"_

#### **The Complete Flow**

Here's how a request flows through Traefik:

```
1. [Browser] → http://myapp.docker
                    ↓
2. [Entrypoint :80] ← "web" entrypoint receives the request
                    ↓
3. [Router] ← Checks rule: Host(`myapp.docker`) ✓ Match!
                    ↓
4. [Service] ← Routes to the configured service
                    ↓
5. [Load Balancer] ← Forwards to container port 8080
                    ↓
6. [Container] ← Your app receives the request
```

#### **Advanced Load Balancer Features**

While we typically use simple port mapping, Traefik's load balancer supports much more:

```yaml
services:
  # Multiple container instances (automatic load balancing)
  web-app:
    image: nginx:alpine
    deploy:
      replicas: 3 # 3 instances of the same app
    labels:
      - "traefik.http.routers.webapp.rule=Host(`webapp.docker`)"
      - "traefik.http.routers.webapp.entrypoints=web"
      # Traefik automatically balances between all 3 instances!

  # Health check configuration
  api-service:
    image: myapi:latest
    labels:
      - "traefik.http.routers.api.rule=Host(`api.docker`)"
      - "traefik.http.routers.api.entrypoints=web"
      - "traefik.http.services.api.loadbalancer.server.port=3000"
      # Configure health checks
      - "traefik.http.services.api.loadbalancer.healthcheck.path=/health"
      - "traefik.http.services.api.loadbalancer.healthcheck.interval=30s"
```

#### **Why This Architecture Matters**

This separation of concerns provides powerful flexibility:

- **Entrypoints**: Control _where_ Traefik listens (ports, protocols)
- **Routers**: Control _which_ requests go _where_ (domains, paths, headers)
- **Services**: Control _how_ traffic reaches your apps (ports, health checks, load balancing)

Example of advanced routing:

```yaml
services:
  # Same app, different routing based on subdomain
  app-v1:
    image: myapp:v1
    labels:
      - "traefik.http.routers.app-v1.rule=Host(`v1.myapp.docker`)"
      - "traefik.http.routers.app-v1.entrypoints=web"
      - "traefik.http.services.app-v1.loadbalancer.server.port=8080"

  app-v2:
    image: myapp:v2
    labels:
      - "traefik.http.routers.app-v2.rule=Host(`v2.myapp.docker`)"
      - "traefik.http.routers.app-v2.entrypoints=web"
      - "traefik.http.services.app-v2.loadbalancer.server.port=8080"

  # Route 90% traffic to v1, 10% to v2 (canary deployment)
  app-main:
    image: myapp:v1
    labels:
      - "traefik.http.routers.app-main.rule=Host(`myapp.docker`)"
      - "traefik.http.routers.app-main.entrypoints=web"
      - "traefik.http.services.app-main.loadbalancer.server.port=8080"
      # Weight-based routing (advanced feature)
      - "traefik.http.services.app-main.loadbalancer.server.weight=90"
```

## HTTPS Support

The proxy automatically exposes both HTTP and HTTPS for all applications configured with `VIRTUAL_HOST`. Both protocols are available without any additional configuration.

### Automatic HTTP and HTTPS Routes

When you set `VIRTUAL_HOST=myapp.local`, you automatically get:

- **HTTP**: `http://myapp.local` (port 80)
- **HTTPS**: `https://myapp.local` (port 443)

```yaml
services:
  myapp:
    image: nginx:alpine
    environment:
      - VIRTUAL_HOST=myapp.local # Creates both HTTP and HTTPS routes automatically
```

### Self-Signed Certificates

Traefik automatically generates self-signed certificates for HTTPS routes. For trusted certificates in development, you can use mkcert to generate wildcard certificates.

### HSTS Headers Disabled for Development

**HTTP Strict Transport Security (HSTS) headers are automatically disabled** for all HTTPS traffic at the entrypoint level to prevent browser caching issues during development. This ensures that:

- Browsers won't remember HTTPS requirements if certificates are changed or revoked
- Switching between different development setups remains seamless
- Certificate issues don't persist in browser cache and block access

This is implemented using Traefik's `disable-hsts` middleware applied to the HTTPS entrypoint, ensuring **all HTTPS traffic** (both dinghy-layer and native Traefik routes) benefits from this development-friendly configuration. This is essential for development environments where certificates may frequently change, expire, or be regenerated.

### Trusted Local Certificates with mkcert

For browser-trusted certificates without warnings, use the `spark-http-proxy certs generate` command. This command automatically handles the entire certificate generation process:

```bash
# Generate wildcard certificate for .loc domains
spark-http-proxy certs generate "*.loc"

# Generate certificates for specific domains
spark-http-proxy certs generate "myapp.local"

# For complex multi-level domains, generate additional certificates:
spark-http-proxy certs generate "*.project.loc"
```

The `certs generate` command automatically:

- **Installs mkcert** if not already available (using Homebrew on macOS)
- **Creates the certificate directory** (`~/.local/spark/http-proxy/certs`)
- **Generates certificates** with safe filenames for wildcard domains
- **Applies the certificate** to the running proxy, without restarting it and
  without dropping connections to anything else it is serving

It ends with a summary of the certificate and whether the proxy serves it:

```
✅ Certificate ready for *.project.loc

  certificate    ~/.local/spark/http-proxy/certs/_wildcard_.project.loc.pem
  private key    ~/.local/spark/http-proxy/certs/_wildcard_.project.loc-key.pem
  covers         app.project.loc, but not a.b.project.loc
  valid          until 2029-03-17
  served         yes, by the running proxy
```

Messages from `mkcert` appear only for a warning, an error or a change to the local CA.

#### Listing, Describing and Removing Certificates

List the certificates currently installed, one row each, with the file that holds the certificate and the one that holds its key:

```bash
spark-http-proxy certs list
```

```
Certificates in ~/.local/spark/http-proxy/certs

DOMAIN                    CERTIFICATE                   KEY
api.spark.loc             api.spark.loc.pem             api.spark.loc-key.pem
*.spark.loc               _wildcard_.spark.loc.pem      _wildcard_.spark.loc-key.pem

2 certificates. Remove one with: spark-http-proxy certs delete '*.spark.loc'
```

A wildcard is stored as `_wildcard_`, and a key that is not beside its certificate shows as `missing`. `certs list` needs neither Docker nor the proxy.

Describe one certificate to see what it covers, its validity, who issued it, and whether the running proxy is serving it. Name a hostname instead of a certificate and the command finds the certificate that covers it, or says why none does:

```bash
spark-http-proxy certs describe "*.spark.loc"
spark-http-proxy certs describe "app.spark.loc"      # covered by *.spark.loc
spark-http-proxy certs describe "a.b.spark.loc"      # not covered: a wildcard matches one label
```

```
*.spark.loc
  certificate    ~/.local/spark/http-proxy/certs/_wildcard_.spark.loc.pem
  private key    ~/.local/spark/http-proxy/certs/_wildcard_.spark.loc-key.pem
  covers         *.spark.loc
  valid          2025-07-13 to 2027-10-13
  issued by      mkcert paolo@workstation
  served         yes, by the running proxy
```

`certs describe` reads the certificate with `openssl`, which sparkdock installs as `openssl@3`. Without a usable `openssl` it stops with a message saying so; the other `certs` commands do not depend on it.

Remove certificate pairs for one or more domains. This deletes both the `.pem` and `-key.pem` files and applies the change to the running proxy, which stops serving the removed certificates without being restarted:

```bash
spark-http-proxy certs delete "nginx.spark.loc"
spark-http-proxy certs delete "*.spark.loc"
spark-http-proxy certs delete "nginx.spark.loc" "api.spark.loc" "*.old.loc"
```

Pass the same domains you used with `certs generate`, including wildcards. The command lists every match, reports any domain it cannot find, and asks for a single confirmation before deleting.

The former names `generate-mkcert`, `list-certs` and `remove-cert` still work, print a deprecation warning naming their replacement, and are no longer listed in the help or the shell completion.

#### Manual Certificate Generation (Alternative)

If you prefer to generate certificates manually using [mkcert](https://github.com/FiloSottile/mkcert) directly:

```bash
# Install the local CA
mkcert -install

# Create the certificates directory
mkdir -p ~/.local/spark/http-proxy/certs

# Generate wildcard certificate for .loc domains
mkcert -cert-file ~/.local/spark/http-proxy/certs/wildcard.loc.pem \
       -key-file ~/.local/spark/http-proxy/certs/wildcard.loc-key.pem \
       "*.loc"
```

**Note**: A certificate written by hand is not picked up on its own. It is applied the next time the proxy starts, or immediately with `spark-http-proxy restart`. Certificates made with `spark-http-proxy certs generate` need neither.

#### Start the proxy

The certificates will be automatically detected and loaded when you start the proxy:

```bash
spark-http-proxy start
```

Start it this way rather than with `docker compose` directly. The command creates the directories the proxy bind-mounts before the containers do. Docker creates a missing bind-mount source itself, owned by root, and a certificate directory owned by root cannot be written to afterwards.

If a machine already reached that state, `certs generate` fails with a permission error and peer routing stops with a `chmod` error. Take the directories back:

```bash
sudo chown -R "$(id -un)" ~/.local/spark/http-proxy/certs ~/.local/spark/http-proxy/state
chmod 700 ~/.local/spark/http-proxy/state
```

The Traefik container's entrypoint script scans `~/.local/spark/http-proxy/certs/` for certificate files and automatically generates the TLS configuration in `/traefik/dynamic/auto-tls.yml`. You don't need to manually edit any configuration files!

Now your `.loc` domains will use trusted certificates! 🎉

✅ `https://myapp.loc` - Trusted
✅ `https://api.loc` - Trusted
✅ `https://project.loc` - Trusted

**Note**: The `*.loc` certificate covers single-level subdomains. For multi-level domains like `app.project.sparkfabrik.loc`, generate additional certificates as shown in the commented example above.

#### How Certificate Matching Works

Traefik automatically matches certificates to incoming HTTPS requests using **SNI (Server Name Indication)**:

1. **Certificate Detection**: The entrypoint script scans `/traefik/certs` and extracts domain information from each certificate's Subject Alternative Names (SAN)
2. **Automatic Matching**: When a browser requests `https://myapp.loc`, Traefik:

   - Receives the domain name via SNI
   - Looks through available certificates for one that matches `myapp.loc`
   - Finds the `*.loc` wildcard certificate and uses it
   - Serves the HTTPS response with the trusted certificate

3. **Wildcard Coverage**:

   - `*.loc` covers: `myapp.loc`, `api.loc`, `database.loc`
   - `*.loc` does NOT cover: `sub.myapp.loc`, `api.project.loc`
   - For multi-level domains, generate specific certificates like `*.project.loc`

4. **Fallback**: If no matching certificate is found, Traefik generates a self-signed certificate for that domain

You can see which domains each certificate covers in the container logs when it starts up.

### Using Traefik Labels Instead of VIRTUAL_HOST

If you prefer to use Traefik labels instead of `VIRTUAL_HOST`, you can achieve the same HTTP and HTTPS routes manually:

```yaml
services:
  myapp:
    image: nginx:alpine
    labels:
      # HTTP router
      - "traefik.http.routers.myapp.rule=Host(`myapp.local`)"
      - "traefik.http.routers.myapp.entrypoints=http"
      - "traefik.http.routers.myapp.service=myapp"

      # HTTPS router
      - "traefik.http.routers.myapp-tls.rule=Host(`myapp.local`)"
      - "traefik.http.routers.myapp-tls.entrypoints=https"
      - "traefik.http.routers.myapp-tls.tls=true"
      - "traefik.http.routers.myapp-tls.service=myapp"

      # Service configuration
      - "traefik.http.services.myapp.loadbalancer.server.port=80"
```

This manual approach gives you the same result as `VIRTUAL_HOST=myapp.local` but with more control over the configuration.

## Dinghy Layer Compatibility

This HTTP proxy provides compatibility with the original [dinghy-http-proxy](https://github.com/codekitchen/dinghy-http-proxy) environment variables:

### Supported Environment Variables

| Variable       | Support     | Description                      |
| -------------- | ----------- | -------------------------------- |
| `VIRTUAL_HOST` | ✅ **Full** | Automatic HTTP and HTTPS routing |
| `VIRTUAL_PORT` | ✅ **Full** | Backend port configuration       |

### Borrowed from nginx-proxy

`VIRTUAL_PATH` is not a dinghy-http-proxy variable. It comes from
[nginx-proxy](https://github.com/nginx-proxy/nginx-proxy), which uses it for the
same purpose:

| Variable       | Support     | Description                                          |
| -------------- | ----------- | ---------------------------------------------------- |
| `VIRTUAL_PATH` | ✅ **Full** | Mount a container under a path of its `VIRTUAL_HOST` |
| `VIRTUAL_DEST` | ❌ **None** | Rewriting the path before the backend sees it        |

Without `VIRTUAL_DEST` the request reaches the backend unchanged, which matches
both nginx-proxy's own default and how an ingress forwards a path prefix.

### Migration Notes

- **Security**: **`exposedByDefault: false`** ensures only containers with `VIRTUAL_HOST` or `traefik.*` labels are managed
- **HTTPS**: Unlike the original dinghy-http-proxy, HTTPS is automatically enabled for all `VIRTUAL_HOST` entries
- **Multiple domains**: Comma-separated domains in `VIRTUAL_HOST` work the same way
- **Container selection**: Unmanaged containers are completely ignored, preventing accidental exposure

## DNS Server

The HTTP proxy includes a **built-in DNS server** that automatically resolves configured domains to localhost, eliminating the need to manually edit `/etc/hosts` or configure system DNS.

### DNS Configuration

The DNS server supports both **Top-Level Domains (TLDs)** and **specific domains**:

```yaml
# docker-compose.yml
services:
  dns:
    environment:
      # Configure which domains to handle (comma-separated)
      - HTTP_PROXY_DNS_TLDS=loc,dev # Handle any *.loc and *.dev domains
      - HTTP_PROXY_DNS_TLDS=spark.loc,api.dev # Handle only specific domains
      - HTTP_PROXY_DNS_TLDS=loc # Handle any *.loc domains (default)

      # Where to resolve domains (default: 127.0.0.1)
      - HTTP_PROXY_DNS_TARGET_IP=127.0.0.1

      # DNS server port (default: 19322)
      - HTTP_PROXY_DNS_PORT=19322
```

### DNS Usage Patterns

#### TLD Support (Recommended)

Configure TLDs to handle any subdomain automatically:

```bash
# Environment: HTTP_PROXY_DNS_TLDS=loc
✅ myapp.loc → 127.0.0.1
✅ api.loc → 127.0.0.1
✅ anything.loc → 127.0.0.1
❌ myapp.dev → Not handled
```

#### Multiple TLDs

Support multiple development TLDs:

```bash
# Environment: HTTP_PROXY_DNS_TLDS=loc,dev,docker
✅ myapp.loc → 127.0.0.1
✅ api.dev → 127.0.0.1
✅ service.docker → 127.0.0.1
```

#### Specific Domains

Handle only specific domains for precise control:

```bash
# Environment: HTTP_PROXY_DNS_TLDS=spark.loc,api.dev
✅ spark.loc → 127.0.0.1
✅ api.dev → 127.0.0.1
❌ other.loc → Not handled
❌ different.dev → Not handled
```

### System DNS Configuration

To use the built-in DNS server, configure your system to use it for domain resolution:

#### Linux (systemd-resolved)

```bash
# Configure systemd-resolved to use http-proxy DNS for .loc domains
sudo mkdir -p /etc/systemd/resolved.conf.d
sudo tee /etc/systemd/resolved.conf.d/http-proxy.conf > /dev/null <<EOF
[Resolve]
DNS=172.17.0.1:19322
Domains=~loc
EOF

# Restart systemd-resolved to apply changes
sudo systemctl restart systemd-resolved

# Verify configuration
systemd-resolve --status
```

**⚠️ Known Limitation**: systemd-resolved may route some external domain queries to the HTTP proxy DNS server, resulting in `REFUSED` responses in the logs. This doesn't affect functionality - external domains resolve through fallback mechanisms. **Solutions:**

- **Accept current behavior** (recommended): The `REFUSED` responses are correct and harmless
- **See [systemd-resolved limitations documentation](docs/linux-systemd-resolved-issues.md)** for details

#### macOS

```bash
# Configure specific domains (recommended)
sudo mkdir -p /etc/resolver
echo "nameserver 127.0.0.1" | sudo tee /etc/resolver/loc
echo "port 19322" | sudo tee -a /etc/resolver/loc
```

#### Manual Testing

You can test DNS resolution manually without system configuration:

```bash
# Test with dig (UDP - default)
dig @127.0.0.1 -p 19322 myapp.loc

# Test with dig (TCP - useful for Lima and other virtualization environments)
dig @127.0.0.1 -p 19322 +tcp myapp.loc

# Test with nslookup
nslookup myapp.loc 127.0.0.1 19322

# Test with curl (using custom DNS)
curl --dns-servers 127.0.0.1:19322 http://myapp.loc
```

## Peer routing

Peer routing lets you reach containers on your other machines by the same hostname over Tailscale or NetBird. It is off by default. Each machine runs its own proxy and still resolves development domains to localhost.

### How it works

The local proxy serves its own containers first. If a hostname has no local route, the proxy can forward it to a peer that serves it. It keeps the HTTP `Host` header and the scheme: HTTP requests go to port 80 of the peer and HTTPS requests to port 443, so the application sees the scheme the browser used. A hostname the peer serves only over HTTP is reached on port 80 in both cases. HTTPS terminates on the machine making the request, which does not verify the certificate of the peer. Install a certificate for each forwarded hostname on that machine, for example with `spark-http-proxy certs generate app.loc`.

#### Request path

```mermaid
sequenceDiagram
    participant B as Browser on machine A
    participant D as DNS server on machine A
    participant PA as Proxy on machine A
    participant CA as Container on machine A
    participant PB as Proxy on machine B
    participant CB as Container on machine B

    B->>D: where is app.loc?
    D-->>B: 127.0.0.1, as it does for every name
    Note over B,PA: HTTPS terminates here, with machine A's own certificates
    B->>PA: GET / (Host: app.loc)

    alt a local container serves app.loc
        PA->>CA: GET / (Host: app.loc)
        CA-->>PA: 200
    else no local container serves it
        Note over PA,PB: same scheme as the browser, Host header unchanged
        PA->>PB: GET / (Host: app.loc)
        PB->>CB: GET / (Host: app.loc)
        CB-->>PB: 200
        PB-->>PA: 200
    end

    PA-->>B: 200
```

#### Discovery cycle

```mermaid
flowchart LR
    TS["Tailscale status"] --> Owner["Same Tailscale user"]
    NB["NetBird status"] --> Match["Match name, IPv4 and management URL to snapshot"]
    Owner --> Overlap["Skip addresses in overlapping VPN ranges"]
    Match --> Overlap
    Overlap --> Probe["Read declared peers' routing tables"]
    Probe --> Routes["Write routes for hostnames served only by peers"]
    Routes --> Traefik["Local Traefik file provider"]
```

One discovery cycle checks both networks. It contacts only devices that pass the network's trust check, and only adopts routing rules from proxies that declare themselves. It uses NetBird when it finds the same proxy installation over both VPNs. Only routes that a peer serves directly are eligible, which prevents forwarding loops.

Discovery skips phones, tablets and TVs identified by their OS. Tailscale supplies OS in its status and NetBird records it at sign-in. Older NetBird snapshots still work. Sign in again to record device OS.

When a probe fails, discovery doubles the delay between attempts up to 15 minutes, and checks a device again as soon as it comes back online. The normal discovery interval and status freshness limits stay independent. `peers refresh` clears peer delays and immediately checks every eligible device.

### What the proxy trusts

- **Tailscale.** The current status must show an online device with the same Tailscale user ID as yours. The proxy uses the daemon socket when available and a host-written status file otherwise.
- **NetBird.** On each machine, sign in once through the NetBird management server. The proxy saves a local snapshot of your devices and discards the login tokens. On every discovery cycle it requires the status and snapshot to identify the same management URL and the peer's DNS name and IPv4 address to match. Sign in again on each machine after adding or removing a device or after its address changes. The snapshot stays valid until replaced. Device names and addresses can be reassigned, so refresh it after removing a device.

When both VPNs are up, addresses in the intersection of NetBird's reported IPv4 range and Tailscale's `100.64.0.0/10` range are skipped. The operating system could otherwise send the traffic over the wrong VPN. This applies even when peer routing is enabled for only one VPN. The report identifies the addresses that were skipped. If a network’s trust input fails, the proxy withdraws the affected routes, even during a local Traefik API outage.

### Enable and manage peer routing

Enable the VPN you use on each machine.

```bash
spark-http-proxy peers enable tailscale
```

```bash
spark-http-proxy peers enable netbird
```

If the proxy is stopped, run `spark-http-proxy start` after enabling the network.

Enabling a network checks its client and status before saving the setting. The first NetBird enable prompts for browser sign-in if the snapshot is missing. Both networks can be enabled. For each network, an explicit environment variable overrides the saved choice for that invocation. The status shows which setting the running service used.

| Command                                              | What it does                                                                                                                                                                                   |
| ---------------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `peers` or `peers status`                            | Shows forwarding, warnings and collisions. Groups devices without a running proxy by network and shows the earliest scheduled retry. Marks the report as historical when the proxy is stopped. |
| `peers status --all`                                 | Shows individual devices, including skipped phones, tablets and TVs.                                                                                                                           |
| `peers status --json`                                | Prints JSON. Combine with `--all` for the full JSON report.                                                                                                                                    |
| `peers enable tailscale` or `peers enable netbird`   | Saves the choice and applies it if the proxy is running.                                                                                                                                       |
| `peers disable tailscale` or `peers disable netbird` | Saves the choice and stops forwarding over that VPN.                                                                                                                                           |
| `peers login netbird`                                | Replaces the snapshot after browser sign-in and local-device ownership verification.                                                                                                           |
| `peers refresh`                                      | Writes fresh host status, resets peer back-off and waits for the requested discovery cycle.                                                                                                    |

The old `start-with-tailscale`, `stop-tailscale`, `tailscale-peers`, and `tailscale-status` names remain available. On Linux, a systemd user timer writes host status every 30 seconds. On macOS, a launchd agent writes it every 30 seconds when NetBird is enabled. With Tailscale alone, the launchd interval defaults to five minutes. Both writers check installed clients so discovery can detect overlap. Disable both networks before uninstalling to remove the scheduler.

### Settings

Run `spark-http-proxy show-config` to see the resolved settings and host paths.

| Variable                                        | Default                                    | Meaning                                                                                                            |
| ----------------------------------------------- | ------------------------------------------ | ------------------------------------------------------------------------------------------------------------------ |
| `HTTP_PROXY_TAILSCALE_ENABLED`                  | `false`                                    | Overrides the saved Tailscale choice for the current run.                                                          |
| `HTTP_PROXY_TAILSCALE_SOURCE`                   | Detected                                   | Uses `socket` if the daemon socket exists and `file` otherwise.                                                    |
| `HTTP_PROXY_TAILSCALE_SOCKET`                   | `/var/run/tailscale/tailscaled.sock`       | Daemon socket used by the socket source.                                                                           |
| `HTTP_PROXY_TAILSCALE_STATUS_FILE`              | `/state/tailscale-status.json`             | Container path for file-based Tailscale status.                                                                    |
| `HTTP_PROXY_TAILSCALE_STATUS_MAX_AGE`           | `10m`                                      | Maximum age of Tailscale status read from a file.                                                                  |
| `HTTP_PROXY_TAILSCALE_AGENT_PATH`               | Host `PATH` plus system and Homebrew paths | Search path for both scheduled host writers.                                                                       |
| `HTTP_PROXY_TAILSCALE_REFRESH_INTERVAL`         | `60s`                                      | Discovery interval for both VPNs.                                                                                  |
| `HTTP_PROXY_TAILSCALE_REFRESH_TIMEOUT`          | `30s`                                      | How long `peers refresh` waits for its report.                                                                     |
| `HTTP_PROXY_NETBIRD_ENABLED`                    | `false`                                    | Overrides the saved NetBird choice for the current run.                                                            |
| `HTTP_PROXY_NETBIRD_STATUS_MAX_AGE`             | `10m`                                      | Maximum age of the host-written NetBird status.                                                                    |
| `HTTP_PROXY_NETBIRD_ISSUER`                     | Management URL plus `/oauth2`              | HTTPS issuer for device login.                                                                                     |
| `HTTP_PROXY_NETBIRD_CLIENT_ID`                  | `netbird-cli`                              | OAuth client ID for device login.                                                                                  |
| `HTTP_PROXY_NETBIRD_STATUS_FILE`                | `/state/netbird-status.json`               | Service input for custom Compose setups. The stock CLI writes the default file.                                    |
| `HTTP_PROXY_NETBIRD_SNAPSHOT_FILE`              | `/state/netbird-snapshot.json`             | Service input and login output for custom Compose setups. The stock CLI expects the default file.                  |
| `HTTP_PROXY_NETBIRD_ENABLED_ORIGIN`             | Set by the CLI                             | Records where the effective NetBird setting came from for the report.                                              |
| `HTTP_PROXY_HOST_UID` and `HTTP_PROXY_HOST_GID` | The CLI caller's IDs                       | Ownership of service-written state files. Set both explicitly if you run Compose directly and want host ownership. |

The host state directory is `~/.local/spark/http-proxy/state`. The CLI creates it with mode `0700`. The VPN status files and NetBird snapshot use mode `0600`. Keep the directory private because these files determine where the proxy forwards traffic.

### What enabling it exposes

Forwarding lets your other devices reach development containers, which often have no authentication. The proxy publishes ports 80, 443 and 30000 on all interfaces by default. You can limit access through Compose port bindings or a firewall. Port 30000 exposes Traefik's unauthenticated route API, including project hostnames and rules. The proxy declaration identifies the software. Tailscale ownership and the NetBird snapshot determine which peers your proxy contacts.

See [Peer routing troubleshooting](docs/peer-routing-troubleshooting.md) for hidden NetBird peers, outdated snapshots, overlapping ranges and device login errors.

## Metrics & Monitoring

Monitor your HTTP proxy traffic with built-in Prometheus metrics and Grafana dashboards:

```bash
# Start with monitoring stack (Prometheus + Grafana)
spark-http-proxy start-with-metrics
```

### Grafana Dashboard

Access the pre-configured Grafana dashboard at `http://localhost:3000` (admin/admin):

![Grafana Dashboard](docs/images/grafana.png)

The dashboard provides insights into:

- Request rates and response times
- HTTP status codes distribution
- Active connections and bandwidth usage
- Container routing statistics

### Traefik Dashboard

Monitor routing rules and service health at `http://localhost:8080`:

![Traefik Dashboard](docs/images/traefik-1.png)

The Traefik dashboard shows:

- Active routes and services
- Real-time traffic flow
- Health check status
- Load balancer configuration

Both dashboards are automatically configured and ready to use with no additional setup required.
