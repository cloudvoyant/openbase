#!/usr/bin/env bash
set -euo pipefail
META_URL="http://metadata.google.internal/computeMetadata/v1/instance/attributes"
meta() { curl -fsS -H "Metadata-Flavor: Google" "${META_URL}/$1" 2>/dev/null || true; }
SSH_USER="$(meta openbase-ssh-user)"; SSH_USER="${SSH_USER:-__SSH_USER__}"
IDLE_MINUTES="$(meta openbase-idle-shutdown-minutes)"; IDLE_MINUTES="${IDLE_MINUTES:-__IDLE_MINUTES__}"
CA_PUBKEY="$(meta openbase-ca-pubkey)"
MISE_TOML="$(meta openbase-mise-toml)"
FNOX_TOML="$(meta openbase-fnox-toml)"
if ! id -u "${SSH_USER}" >/dev/null 2>&1; then
  useradd -m -s /bin/bash "${SSH_USER}"
  printf '%s ALL=(ALL) NOPASSWD:ALL\n' "${SSH_USER}" > "/etc/sudoers.d/90-${SSH_USER}"
  chmod 0440 "/etc/sudoers.d/90-${SSH_USER}"
fi
USER_HOME="$(getent passwd "${SSH_USER}" | cut -d: -f6)"
if [[ -n "${CA_PUBKEY}" ]]; then
  printf '%s\n' "${CA_PUBKEY}" > /etc/ssh/trusted_user_ca.pub
  printf 'TrustedUserCAKeys /etc/ssh/trusted_user_ca.pub\nPubkeyAuthentication yes\nPasswordAuthentication no\n' > /etc/ssh/sshd_config.d/90-openbase-ca.conf
  systemctl reload ssh || systemctl reload sshd || true
fi
if [[ ! -x "${USER_HOME}/.local/bin/mise" ]] && ! command -v mise >/dev/null 2>&1; then
  su - "${SSH_USER}" -c 'curl -fsSL https://mise.run | sh'
fi
mkdir -p "${USER_HOME}/.config/mise"
if [[ -n "${MISE_TOML}" ]]; then
  printf '%s\n' "${MISE_TOML}" > "${USER_HOME}/.config/mise/config.toml"
  chown -R "${SSH_USER}:${SSH_USER}" "${USER_HOME}/.config/mise"
  su - "${SSH_USER}" -c 'export PATH="$HOME/.local/bin:$PATH"; mise trust "$HOME/.config/mise/config.toml" && mise install --yes'
fi
if [[ -n "${FNOX_TOML}" ]]; then
  printf '%s\n' "${FNOX_TOML}" > "${USER_HOME}/fnox.toml"
  chown "${SSH_USER}:${SSH_USER}" "${USER_HOME}/fnox.toml"
fi
if [[ "${IDLE_MINUTES}" =~ ^[0-9]+$ ]] && (( IDLE_MINUTES > 0 )); then
  cat > /usr/local/bin/openbase-idle-watchdog.sh <<'WATCHDOG'
#!/usr/bin/env bash
set -euo pipefail
STATE="/var/run/openbase-last-active"
NOW="$(date +%s)"
META_URL="http://metadata.google.internal/computeMetadata/v1/instance/attributes"
ACTIVE_CHECK="$(curl -fsS -H "Metadata-Flavor: Google" "${META_URL}/openbase-idle-active-check" 2>/dev/null || true)"
active=0
if who | grep -q .; then active=1; fi
if pgrep -x tmux >/dev/null 2>&1; then
  if tmux list-clients 2>/dev/null | grep -q .; then active=1; fi
  if tmux list-panes -a -F '#{pane_current_command}' 2>/dev/null | grep -qvE '^(bash|zsh|sh|fish)$'; then active=1; fi
fi
if [[ -n "${ACTIVE_CHECK}" ]] && bash -c "${ACTIVE_CHECK}" >/dev/null 2>&1; then active=1; fi
if (( active == 1 )) || [[ ! -f "${STATE}" ]]; then echo "${NOW}" > "${STATE}"; exit 0; fi
if (( NOW - $(cat "${STATE}") >= ${1:-30} * 60 )); then systemctl poweroff; fi
WATCHDOG
  chmod 0755 /usr/local/bin/openbase-idle-watchdog.sh
  printf '[Unit]\nDescription=OpenBase VM Idle Watchdog\n[Service]\nType=oneshot\nExecStart=/usr/local/bin/openbase-idle-watchdog.sh %s\n' "${IDLE_MINUTES}" > /etc/systemd/system/openbase-idle-shutdown.service
  printf '[Unit]\nDescription=OpenBase VM Idle Watchdog Timer\n[Timer]\nOnBootSec=5min\nOnUnitActiveSec=1min\n[Install]\nWantedBy=timers.target\n' > /etc/systemd/system/openbase-idle-shutdown.timer
  systemctl daemon-reload && systemctl enable --now openbase-idle-shutdown.timer
fi
