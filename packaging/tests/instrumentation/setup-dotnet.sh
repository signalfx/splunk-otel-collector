#!/bin/bash

set -euo pipefail

# TARGETARCH-style arch name (amd64 or arm64), defaults to amd64
ARCH="${1:-amd64}"
case "$ARCH" in
    arm64) DOTNET_ARCH="arm64" ;;
    *)     DOTNET_ARCH="x64" ;;
esac

DOTNET_SDK_HOME=/opt/dotnet-sdk
DOTNET_BIN=${DOTNET_SDK_HOME}/dotnet
DOTNET_APP_HOME=/opt/dotnet
DOTNET_SDK_VERSION=10.0.404

useradd -r -m -U -d $DOTNET_APP_HOME -s /bin/false dotnet

wget -nv "https://builds.dotnet.microsoft.com/dotnet/Sdk/${DOTNET_SDK_VERSION}/dotnet-sdk-${DOTNET_SDK_VERSION}-linux-${DOTNET_ARCH}.tar.gz" -O dotnet-sdk.tar.gz
mkdir -p $DOTNET_SDK_HOME
tar -xzf dotnet-sdk.tar.gz -C $DOTNET_SDK_HOME
rm -f dotnet-sdk.tar.gz
chmod a+x $DOTNET_BIN

# The SHA below is the commit targeted for the sample application
wget -nv https://github.com/docker/docker-dotnet-sample/archive/c7f01a5a7f2058bc1e1e29f8cfdb92fd1800054d.tar.gz -O docker-dotnet-sample.tar.gz
tar -xzf docker-dotnet-sample.tar.gz -C /tmp
rm -f docker-dotnet-sample.tar.gz
# The pinned sample targets .NET 8. Build it for .NET 10 for the bundled agent.
$DOTNET_BIN publish /tmp/docker-dotnet-sample-c7f01a5a7f2058bc1e1e29f8cfdb92fd1800054d/src \
    -p:TargetFramework=net10.0 -a "$DOTNET_ARCH" -o $DOTNET_APP_HOME
chown -R dotnet:dotnet $DOTNET_APP_HOME

mkdir -p /etc/systemd/system
cat <<EOH > /etc/systemd/system/dotnet.service
[Unit]
After=network.target

[Service]
Type=simple
User=dotnet
Group=dotnet
WorkingDirectory=${DOTNET_APP_HOME}
ExecStart=${DOTNET_BIN} ${DOTNET_APP_HOME}/myWebApp.dll
ExecStop=/bin/kill -TERM \$MAINPID
Restart=on-failure

[Install]
WantedBy=multi-user.target
EOH
