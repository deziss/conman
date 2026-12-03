#!/bin/bash
set -e

# Configuration — supplied via environment; no credentials in the repo.
#   REMOTE_USER / REMOTE_HOST are required.
#   Prefer SSH keys (then REMOTE_PASS stays unset). If you must use a
#   password, export REMOTE_PASS in your shell; sshpass will use it and
#   warn. Host key checking stays ON by default — set
#   SSH_HOST_KEY_CHECKING=no only on throwaway lab networks.
: "${REMOTE_USER:?export REMOTE_USER first}"
: "${REMOTE_HOST:?export REMOTE_HOST first}"
REMOTE_PASS="${REMOTE_PASS:-}"
SSH_HOST_KEY_CHECKING="${SSH_HOST_KEY_CHECKING:-yes}"
IMAGE_NAME="conman-agent"
IMAGE_TAG="latest"
SERVER_URL="http://192.168.122.1:5173" # Assuming this is the host IP reachable from the VM

echo "🚀 Building Docker image for linux/amd64..."
# Build from the root context using the agent dockerfile
cd "$(dirname "$0")/.."
# Ensure we are building for the correct platform
docker build --platform linux/amd64 -t ${IMAGE_NAME}:${IMAGE_TAG} -f agent/Dockerfile agent/

echo "💾 Saving image to tarball..."
docker save ${IMAGE_NAME}:${IMAGE_TAG} | gzip > conman-agent.tar.gz

# Route traffic through ssh (or sshpass when REMOTE_PASS is exported) so
# plain `ssh ... <<EOF` heredocs keep working.
if [ -n "${REMOTE_PASS}" ]; then
  SSH_CMD=(sshpass -p "${REMOTE_PASS}" ssh -o "StrictHostKeyChecking=${SSH_HOST_KEY_CHECKING}")
  SCP_CMD=(sshpass -p "${REMOTE_PASS}" scp -o "StrictHostKeyChecking=${SSH_HOST_KEY_CHECKING}")
else
  SSH_CMD=(ssh -o "StrictHostKeyChecking=${SSH_HOST_KEY_CHECKING}")
  SCP_CMD=(scp -o "StrictHostKeyChecking=${SSH_HOST_KEY_CHECKING}")
fi

echo "📦 Transferring image to ${REMOTE_HOST}..."
"${SCP_CMD[@]}" conman-agent.tar.gz ${REMOTE_USER}@${REMOTE_HOST}:~/conman-agent.tar.gz

echo "🔄 Deploying on remote host..."
"${SSH_CMD[@]}" ${REMOTE_USER}@${REMOTE_HOST} << EOF
  echo "📥 Loading image..."
  gunzip -c ~/conman-agent.tar.gz | docker load

  echo "🛑 Stopping existing container..."
  docker stop conman-agent || true
  docker rm conman-agent || true

  echo "🚀 Starting new container..."
  # Run with host networking or port mapping. Host networking is easiest for agent to reach docker socket and be reached if needed.
  # But for reverse proxying (agent connects to server), we just need outbound access.
  # Using host network to simplify accessing the docker socket.
  docker run -d \
    --name conman-agent \
    --restart unless-stopped \
    --network host \
    -v /var/run/docker.sock:/var/run/docker.sock:ro \
    -e AGENT_NAME=remote-worker-1 \
    -e AGENT_ID=c0c96319-4fda-486d-9c25-7c8c1ac94ba4 \
    -e CONMAN_SERVER_URL=${SERVER_URL} \
    -e AGENT_MODE=hybrid \
    -e COLLECT_INTERVAL=10s \
    -e SCRAPE_PORT=9091 \
    -e SCRAPE_ENABLED=true \
    -e ADVERTISED_ADDRESS=${REMOTE_HOST} \
    ${IMAGE_NAME}:${IMAGE_TAG}

  rm ~/conman-agent.tar.gz
EOF

rm conman-agent.tar.gz
echo "✅ Deployment complete!"
