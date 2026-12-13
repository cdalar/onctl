#!/bin/sh
# Run as root inside the image `onctl images build` makes (imagebuild.go):
# adds what a microVM needs and a container doesn't -- an init, an ssh
# server, and nothing identifying baked in. With "service" as its argument
# the image also has a container command, in onctl-container.service.
#
# Installs nothing when the image already has systemd and sshd, so such an
# image builds without internet access.
set -eu
PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin
export PATH

if [ "${1:-}" = service ]; then
  # Packages enable their units as they're installed, though in a container
  # none ever ran. In a VM they would, next to the container's own command:
  # nginx's nginx.service and its `nginx -g ...`, both after port 80.
  find /etc/systemd/system -path '*.wants/*' -delete 2>/dev/null || true
fi

if ! { [ -e /sbin/init ] && command -v systemctl && command -v sshd; } >/dev/null 2>&1; then
  if command -v apt-get >/dev/null; then
    export DEBIAN_FRONTEND=noninteractive
    apt-get update
    apt-get install -y --no-install-recommends \
      systemd systemd-sysv udev openssh-server iproute2 chrony ca-certificates
    apt-get clean
  elif command -v dnf >/dev/null; then
    dnf install -y systemd openssh-server iproute chrony ca-certificates
  elif command -v microdnf >/dev/null; then
    microdnf install -y systemd openssh-server iproute chrony ca-certificates
  else
    echo "onctl: can't be made bootable: the image has no apt-get or dnf to install systemd and sshd with (Alpine, distroless, scratch?); use a Debian, Ubuntu or RHEL-like base" >&2
    exit 1
  fi
fi

# Each VM makes its own on first boot: keys in the image would be shared by
# every VM, and any of them could pass for another.
rm -f /etc/ssh/ssh_host_*
: >/etc/machine-id

# Debian images forbid starting services from package scripts; in a VM,
# upgrades must restart what they update.
rm -f /usr/sbin/policy-rc.d

# A VM resumed from a pause has the clock it was paused with. /dev/ptp0 is
# the host's clock; step to it however far off ours is.
for conf in /etc/chrony/chrony.conf /etc/chrony.conf; do
  if [ -f "$conf" ] && ! grep -q '^refclock PHC /dev/ptp0' "$conf"; then
    printf '%s\n' '# onctl' 'refclock PHC /dev/ptp0 poll 0 dpoll -2 prefer trust' 'makestep 1.0 -1' >>"$conf"
  fi
done

# Debian's unit is ssh, RHEL's sshd.
unit_exists() { [ -e "/lib/systemd/system/$1.service" ] || [ -e "/usr/lib/systemd/system/$1.service" ]; }
if unit_exists ssh; then systemctl enable ssh; else systemctl enable sshd; fi
if unit_exists chrony; then systemctl enable chrony
elif unit_exists chronyd; then systemctl enable chronyd; fi
systemctl enable onctl-ssh-host-keys
if [ "${1:-}" = service ]; then systemctl enable onctl-container; fi
systemctl set-default multi-user.target
# /etc/resolv.conf is written by the build; resolved would replace it.
systemctl mask systemd-resolved
