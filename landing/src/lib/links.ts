// Canonical project links shared by the nav, hero, install section and footer
// so a repo rename only has to be changed here.
export const GITHUB_URL = 'https://github.com/asta-nguyen/kamehadb';
export const RELEASES_URL = `${GITHUB_URL}/releases/latest`;

// The release workflow attaches install.sh and install.ps1 to every published
// release, so `releases/latest/download` always serves the newest installer.
const LATEST_DOWNLOAD_URL = `${RELEASES_URL}/download`;
export const INSTALL_COMMANDS = {
  unix: `curl -fsSL ${LATEST_DOWNLOAD_URL}/install.sh | sh`,
  windows: `irm ${LATEST_DOWNLOAD_URL}/install.ps1 | iex`,
} as const;

// README section with the steps for a browser-downloaded (quarantined) macOS copy.
export const GATEKEEPER_HELP_URL = `${GITHUB_URL}#macos-gatekeeper`;
