#!/bin/sh

# Traefik entrypoint script that auto-generates TLS configuration from user certificates

CERTS_DIR="/traefik/certs"
DYNAMIC_DIR="/traefik/dynamic"
TLS_CONFIG_FILE="${DYNAMIC_DIR}/auto-tls.yml"
# Built here and renamed into place, so a write that fails partway leaves the
# previous configuration serving rather than a truncated file serving nothing.
# The .tmp suffix is what dinghy-layer and tailscale-peers already use in this
# directory. The pid is ours: a scan can run at container start and from the CLI
# at the same time, and a shared name would have them build one file between
# them and rename the result into place looking intact.
TLS_CONFIG_TMP="${TLS_CONFIG_FILE}.$$.tmp"

# Outside the tailscale-peer-*.yaml glob cleared below.
DECLARATION_FILE="spark-http-proxy-declaration.yaml"
INSTALLATION_ID_FILE="${DYNAMIC_DIR}/spark-http-proxy-installation-id"

# Leaves no certificate referenced. Removing the last certificate lands here, and
# without this the previous file survives, pointing at files that are gone.
write_empty_tls_config() {
    if ! cat > "${TLS_CONFIG_TMP}" << 'EOF'
# Auto-generated TLS configuration from user certificates
tls:
  certificates: []
EOF
    then
        echo "Failed to write ${TLS_CONFIG_FILE}" >&2
        rm -f "${TLS_CONFIG_TMP}"
        return 1
    fi

    if ! mv "${TLS_CONFIG_TMP}" "${TLS_CONFIG_FILE}"; then
        echo "Failed to replace ${TLS_CONFIG_FILE}" >&2
        rm -f "${TLS_CONFIG_TMP}"
        return 1
    fi

    echo "No certificates to reference, wrote an empty list to ${TLS_CONFIG_FILE}"
}

generate_tls_config() {
    echo "Scanning for certificates in ${CERTS_DIR}..."

    # Check if certificates directory exists and has files
    if [ ! -d "${CERTS_DIR}" ]; then
        echo "No certificates directory found at ${CERTS_DIR}"
        write_empty_tls_config
        return
    fi

    # Certificate files, both .pem and .crt. Private keys are <name>-key.pem or
    # <name>-key.crt, excluded by suffix: a substring match on -key also dropped
    # certificates for hostnames such as my-keycloak.spark.loc.
    cert_files=$(find "${CERTS_DIR}" \( -name "*.pem" -o -name "*.crt" \) ! -name "*-key.pem" ! -name "*-key.crt")

    if [ -z "$cert_files" ]; then
        echo "No certificate files found in ${CERTS_DIR}"
        write_empty_tls_config
        return
    fi

    echo "Found certificates, generating TLS configuration..."

    # Start TLS configuration. Every write is checked: the file is what makes
    # Traefik serve these certificates, and the CLI reads this function's status
    # to decide whether to tell the user they were applied.
    if ! cat > "${TLS_CONFIG_TMP}" << 'EOF'
# Auto-generated TLS configuration from user certificates
tls:
  certificates:
EOF
    then
        echo "Failed to write ${TLS_CONFIG_FILE}" >&2
        rm -f "${TLS_CONFIG_TMP}"
        return 1
    fi

    # Process each certificate file
    for cert_file in $cert_files; do
        # Get the basename without extension
        cert_base=$(basename "$cert_file" .pem)
        cert_base=$(basename "$cert_base" .crt)

        # Look for corresponding key file
        key_file=""
        for ext in pem crt key; do
            possible_key="${CERTS_DIR}/${cert_base}-key.${ext}"
            if [ -f "$possible_key" ]; then
                key_file="$possible_key"
                break
            fi

            possible_key="${CERTS_DIR}/${cert_base}.key"
            if [ -f "$possible_key" ]; then
                key_file="$possible_key"
                break
            fi
        done

        if [ -n "$key_file" ]; then
            # Extract domains from certificate
            domains=$(openssl x509 -in "$cert_file" -noout -text 2>/dev/null | \
                     grep -A1 "Subject Alternative Name" | \
                     grep "DNS:" | \
                     sed 's/.*DNS://g' | \
                     sed 's/,.*DNS:/ /g' | \
                     sed 's/,.*//g' | \
                     tr -d ' ')

            if [ -n "$domains" ]; then
                echo "  - Adding certificate: $(basename "$cert_file") for domains: $domains"
            else
                echo "  - Adding certificate: $(basename "$cert_file") (auto-detect domains)"
            fi

            # Both branches wrote the same two lines, so they share one write
            # and one check rather than carrying a copy of each.
            if ! cat >> "${TLS_CONFIG_TMP}" << EOF
    - certFile: ${cert_file}
      keyFile: ${key_file}
EOF
            then
                echo "Failed to add $(basename "$cert_file") to ${TLS_CONFIG_FILE}" >&2
                rm -f "${TLS_CONFIG_TMP}"
                return 1
            fi
        else
            echo "  - Warning: No key file found for certificate $(basename "$cert_file")"
        fi
    done

    if ! mv "${TLS_CONFIG_TMP}" "${TLS_CONFIG_FILE}"; then
        echo "Failed to replace ${TLS_CONFIG_FILE}" >&2
        rm -f "${TLS_CONFIG_TMP}"
        return 1
    fi

    echo "TLS configuration written to ${TLS_CONFIG_FILE}"
}

# Writes the middleware that identifies this proxy to other machines.
write_proxy_declaration() {
    if [ ! -s "${INSTALLATION_ID_FILE}" ]; then
        id_tmp=$(mktemp "${INSTALLATION_ID_FILE}.tmp.XXXXXX") || return 1
        if ! cat /proc/sys/kernel/random/uuid > "${id_tmp}"; then
            rm -f "${id_tmp}"
            return 1
        fi
        # The link publishes the complete ID without replacing another writer's.
        ln "${id_tmp}" "${INSTALLATION_ID_FILE}" 2>/dev/null || [ -s "${INSTALLATION_ID_FILE}" ] || {
            rm -f "${id_tmp}"
            return 1
        }
        rm -f "${id_tmp}"
    fi
    installation_id=$(cat "${INSTALLATION_ID_FILE}") || return 1
    case "${installation_id}" in
        ''|*[!0-9a-f-]*) return 1 ;;
    esac

    declaration_path="${DYNAMIC_DIR}/${DECLARATION_FILE}"
    if ! cat > "${declaration_path}.$$.tmp" << EOF
# Generated at startup, do not edit.
http:
  middlewares:
    spark-http-proxy:
      headers:
        customResponseHeaders:
          X-Spark-Http-Proxy: "${installation_id}"
EOF
    then
        rm -f "${declaration_path}.$$.tmp"
        return 1
    fi
    if ! mv "${declaration_path}.$$.tmp" "${declaration_path}"; then
        rm -f "${declaration_path}.$$.tmp"
        return 1
    fi
    echo "Wrote proxy declaration to ${DYNAMIC_DIR}/${DECLARATION_FILE}"
}

# Removes the peer routes a previous run left behind when peer routing is off.
remove_peer_config() {
    if [ "${HTTP_PROXY_TAILSCALE_ENABLED}" = "true" ] || [ "${HTTP_PROXY_NETBIRD_ENABLED}" = "true" ]; then
        return
    fi

    # The glob does not match the declaration file.
    for peer_config in "${DYNAMIC_DIR}"/tailscale-peer-*.yaml; do
        [ -e "${peer_config}" ] || continue
        echo "Peer routing is disabled, removing $(basename "${peer_config}")"
        rm -f "${peer_config}"
    done
}

# Re-run the certificate scan on its own, for a proxy that is already up. The
# CLI uses this to apply a certificate without restarting and dropping every
# connection on the machine.
if [ "${1:-}" = "--tls-only" ]; then
    # The exit status is what the CLI reads to decide whether to tell the user
    # the certificates were applied, so it must be the scan's, not a constant.
    generate_tls_config
    exit $?
fi

# Declare this proxy to other machines. Without a declaration other machines
# simply do not adopt this one, so a failed write must not stop the proxy.
if ! write_proxy_declaration; then
    echo "Failed to write proxy declaration; other machines will not forward to this one" >&2
fi

# Generate TLS configuration from user certificates
generate_tls_config

# Remove peer routes left behind when peer routing is disabled
remove_peer_config

# Traefik uses proxy environment variables for backend connections.
unset HTTP_PROXY http_proxy HTTPS_PROXY https_proxy

# Start Traefik with the original arguments
echo "Starting Traefik..."
exec traefik "$@"
