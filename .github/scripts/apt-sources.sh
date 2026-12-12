#!/usr/bin/env bash
# Prepares apt on a GitHub-hosted Ubuntu runner for the packages kago's jobs
# install, all from the Ubuntu archive.
#
# The runner image lists Microsoft's package repository for Ubuntu
# (packages.microsoft.com/ubuntu/<version>/prod). When that repository
# answered 403, apt-get update failed with "is no longer signed" and the job
# ended before installing anything (rosier.yml, run 48699856146). kago's jobs
# need nothing from it, so it is left out. thirdparty.yml adds Visual Studio
# Code's own repository (packages.microsoft.com/repos/code) after this runs.
#
# A runner once came without the Ubuntu sources, so apt read only
# Microsoft's repository and found none of the packages; the archive is named
# explicitly. A source listed twice only warns. archive.ubuntu.com holds amd64
# only: an arm64 runner (ubuntu-24.04-arm) reads ports.ubuntu.com, and the
# archive's 404 for arm64 failed apt-get update there.
set -euo pipefail

# ubuntu_archive prints the Ubuntu archive that holds this runner's
# architecture.
ubuntu_archive() {
  case "$(dpkg --print-architecture)" in
    amd64 | i386) echo "http://archive.ubuntu.com/ubuntu/" ;;
    *) echo "http://ports.ubuntu.com/ubuntu-ports/" ;;
  esac
}

for source in /etc/apt/sources.list.d/*; do
  [ -f "$source" ] || continue
  if grep -q 'packages\.microsoft\.com/ubuntu/' "$source"; then
    echo "Leaving out $source"
    sudo rm -f "$source"
  fi
done
codename=$(. /etc/os-release && echo "$VERSION_CODENAME")
printf 'Types: deb\nURIs: %s\nSuites: %s %s-updates %s-security\nComponents: main universe\nSigned-By: /usr/share/keyrings/ubuntu-archive-keyring.gpg\n' \
  "$(ubuntu_archive)" "$codename" "$codename" "$codename" | sudo tee /etc/apt/sources.list.d/kago-archive.sources > /dev/null
