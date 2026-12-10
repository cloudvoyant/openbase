#!/usr/bin/env bash
set -euo pipefail

# OpenBase generic GCE VM bootstrapper:
# - Configures easy SSH access (TrustedUserCAKeys when openbase-ca-pubkey metadata is set)
# - Installs/applies mise.toml and optional fnox.toml for the target SSH user
# - Installs and enables the default idle auto-shutdown systemd watchdog

META_URL="http://metadata.google.internal/computeMetadata/v1/instance/attributes"
meta() {
  curl -fsS -H "Metadata-Flavor: Google" "${META_URL}/$1" 2>/dev/null || true
}

SSH_USER="$(meta openbase-ssh-user)"
SSH_USER="${SSH_USER:-openbase}"
INSTANCE_NAME="$(meta openbase-instance-name)"
INSTANCE_NAME="${INSTANCE_NAME:-$(hostname -s)}"
IDLE_MINUTES="$(meta openbase-idle-shutdown-minutes)"
IDLE_MINUTES="${IDLE_MINUTES:-30}"
CA_PUBKEY="$(meta openbase-ca-pubkey)"
MISE_TOML="$(meta openbase-mise-toml)"
FNOX_TOML="$(meta openbase-fnox-toml)"

if ! id -u "${SSH_USER}" >/dev/null 2>&1; then
  useradd -m -s /bin/bash "${SSH_USER}"
  usermod -aG sudo "${SSH_USER}" 2>/dev/null || true
  printf '%s ALL=(ALL) NOPASSWD:ALL\n' "${SSH_USER}" > "/etc/sudoers.d/90-${SSH_USER}"
  chmod 0440 "/etc/sudoers.d/90-${SSH_USER}"
fi

USER_HOME="$(getent passwd "${SSH_USER}" | cut -d: -f6)"

# Configure OpenSSH User CA if provided.
if [[ -n "${CA_PUBKEY}" ]]; then
  printf '%s\n' "${CA_PUBKEY}" > /etc/ssh/trusted_user_ca.pub
  chmod 0644 /etc/ssh/trusted_user_ca.pub
  cat > /etc/ssh/sshd_config.d/90-openbase-ca.conf <<EOF
TrustedUserCAKeys /etc/ssh/trusted_user_ca.pub
PubkeyAuthentication yes
PasswordAuthentication no
EOF
  systemctl reload ssh || systemctl reload sshd || true
fi

# Ensure minimal OS prerequisites to bootstrap mise (tools themselves are installed declaratively via mise.toml).
if ! command -v curl >/dev/null 2>&1 || ! command -v git >/dev/null 2>&1; then
  apt-get update -qq && apt-get install -y -qq curl git ca-certificates
fi

if [[ ! -x "${USER_HOME}/.local/bin/mise" ]] && ! command -v mise >/dev/null 2>&1; then
  su - "${SSH_USER}" -c 'curl -fsSL https://mise.run | sh'
fi

MISE_BIN="${USER_HOME}/.local/bin/mise"
if [[ ! -x "${MISE_BIN}" ]]; then
  MISE_BIN="$(command -v mise)"
fi

# Write mise.toml and optional fnox.toml if supplied via instance metadata.
mkdir -p "${USER_HOME}/.config/mise"
if [[ -n "${MISE_TOML}" ]]; then
  printf '%s\n' "${MISE_TOML}" > "${USER_HOME}/.config/mise/config.toml"
  chown -R "${SSH_USER}:${SSH_USER}" "${USER_HOME}/.config/mise"
  su - "${SSH_USER}" -c "export PATH=\"\$HOME/.local/bin:\$PATH\"; \"${MISE_BIN}\" trust \"${USER_HOME}/.config/mise/config.toml\" && \"${MISE_BIN}\" install --yes"
fi

if [[ -n "${FNOX_TOML}" ]]; then
  printf '%s\n' "${FNOX_TOML}" > "${USER_HOME}/fnox.toml"
  chown "${SSH_USER}:${SSH_USER}" "${USER_HOME}/fnox.toml"
fi

# Persist instance name for prompts / tooling.
printf 'OPENBASE_INSTANCE_NAME=%s\n' "${INSTANCE_NAME}" > /etc/profile.d/openbase-instance.sh
chmod 0644 /etc/profile.d/openbase-instance.sh

# Configure idle auto-shutdown watchdog (enabled by default unless <= 0).
if [[ "${IDLE_MINUTES}" =~ ^[0-9]+$ ]] && (( IDLE_MINUTES > 0 )); then
  cat > /usr/local/bin/openbase-idle-watchdog.sh <<'WATCHDOG'
#!/usr/bin/env bash
set -euo pipefail
STATE_FILE="/var/run/openbase-last-active"
THRESHOLD_MIN="${1:-30}"
NOW="$(date +%s)"

META_URL="http://metadata.google.internal/computeMetadata/v1/instance/attributes"
ACTIVE_CHECK="$(curl -fsS -H "Metadata-Flavor: Google" "${META_URL}/openbase-idle-active-check" 2>/dev/null || true)"

active=0
if who | grep -q .; then active=1; fi
if pgrep -x tmux >/dev/null 2>&1 && tmux list-clients 2>/dev/null | grep -q .; then active=1; fi
if [[ -n "${ACTIVE_CHECK}" ]] && bash -c "${ACTIVE_CHECK}" >/dev/null 2>&1; then active=1; fi

if (( active == 1 )) || [[ ! -f "${STATE_FILE}" ]]; then
  echo "${NOW}" > "${STATE_FILE}"
  exit 0
fi

LAST="$(cat "${STATE_FILE}")"
IDLE_SEC=$(( NOW - LAST ))
if (( IDLE_SEC >= THRESHOLD_MIN * 60 )); then
  logger -t openbase-idle-watchdog "Idle for ${IDLE_SEC}s (>= ${THRESHOLD_MIN}m); shutting down VM."
  systemctl poweroff
fi
WATCHDOG
  chmod 0755 /usr/local/bin/openbase-idle-watchdog.sh

  cat > /etc/systemd/system/openbase-idle-shutdown.service <<EOF
[Unit]
Description=OpenBase VM Idle Auto-Shutdown Watchdog

[Service]
Type=oneshot
ExecStart=/usr/local/bin/openbase-idle-watchdog.sh ${IDLE_MINUTES}
EOF

  cat > /etc/systemd/system/openbase-idle-shutdown.timer <<EOF
[Unit]
Description=Run OpenBase VM Idle Watchdog every minute

[Timer]
OnBootSec=5min
OnUnitActiveSec=1min

[Install]
WantedBy=timers.target
EOF

  systemctl daemon-reload
  systemctl enable --now openbase-idle-shutdown.timer
fi
