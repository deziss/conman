#!/bin/sh
set -e

ENV_FILE=/etc/conman/server.env

# Generate required secrets when their config entries are empty or still have
# the legacy placeholder. Existing customized values are never overwritten.
needs_generated_secret() {
    key=$1
    ! grep -q "^${key}=" "$ENV_FILE" 2>/dev/null ||
        grep -Eq "^${key}=($|change-me-in-production$)" "$ENV_FILE" 2>/dev/null
}

set_generated_secret_if_unset() {
    key=$1
    value=$2
    if grep -q "^${key}=" "$ENV_FILE" 2>/dev/null; then
        if grep -Eq "^${key}=($|change-me-in-production$)" "$ENV_FILE" 2>/dev/null; then
            sed -i "s|^${key}=.*$|${key}=${value}|" "$ENV_FILE"
        fi
    else
        printf '%s=%s\n' "$key" "$value" >> "$ENV_FILE"
    fi
}

if [ -f "$ENV_FILE" ] && {
    needs_generated_secret SECRET_KEY || needs_generated_secret MASTER_API_KEY
}; then
    if command -v openssl >/dev/null 2>&1; then
        RAND_SECRET_KEY=$(openssl rand -hex 32)
        RAND_MASTER_KEY=$(openssl rand -hex 32)
    else
        RAND_SECRET_KEY=$(head -c32 /dev/urandom | od -An -tx1 | tr -d ' \n')
        RAND_MASTER_KEY=$(head -c32 /dev/urandom | od -An -tx1 | tr -d ' \n')
    fi
    set_generated_secret_if_unset SECRET_KEY "$RAND_SECRET_KEY"
    set_generated_secret_if_unset MASTER_API_KEY "$RAND_MASTER_KEY"
    chmod 640 "$ENV_FILE"
fi

# Fix ownership
chown -R conman:conman /var/lib/conman /var/log/conman 2>/dev/null || true

# Reload systemd and enable service
systemctl daemon-reload
systemctl enable conman-server.service

echo ""
echo "Conman Server installed successfully!"
echo ""
echo "  1. Edit configuration: /etc/conman/server.env"
echo "  2. Start the service:  systemctl start conman-server"
echo "  3. Open dashboard:     http://localhost:5173"
echo ""
