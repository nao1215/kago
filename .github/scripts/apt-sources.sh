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
# explicitly. A source listed twice only warns.
set -euo pipefail
for source in /etc/apt/sources.list.d/*; do
  [ -f "$source" ] || continue
  if grep -q 'packages\.microsoft\.com/ubuntu/' "$source"; then
    echo "Leaving out $source"
    sudo rm -f "$source"
  fi
done
codename=$(. /etc/os-release && echo "$VERSION_CODENAME")
printf 'Types: deb\nURIs: http://archive.ubuntu.com/ubuntu/\nSuites: %s %s-updates %s-security\nComponents: main universe\nSigned-By: /usr/share/keyrings/ubuntu-archive-keyring.gpg\n' \
  "$codename" "$codename" "$codename" | sudo tee /etc/apt/sources.list.d/kago-archive.sources > /dev/null
