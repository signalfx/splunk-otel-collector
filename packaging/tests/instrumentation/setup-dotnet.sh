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
DOTNET_APP_FRAMEWORK=net10.0
DOTNET_APP_RUNTIME="linux-${DOTNET_ARCH}"

useradd -r -m -U -d $DOTNET_APP_HOME -s /bin/false dotnet

wget -nv "https://builds.dotnet.microsoft.com/dotnet/Sdk/${DOTNET_SDK_VERSION}/dotnet-sdk-${DOTNET_SDK_VERSION}-linux-${DOTNET_ARCH}.tar.gz" -O dotnet-sdk.tar.gz
mkdir -p $DOTNET_SDK_HOME
tar -xzf dotnet-sdk.tar.gz -C $DOTNET_SDK_HOME
rm -f dotnet-sdk.tar.gz
chmod a+x $DOTNET_BIN

# The SHA below is the commit targeted for the sample application
DOTNET_APP_REVISION=c7f01a5a7f2058bc1e1e29f8cfdb92fd1800054d
DOTNET_APP_SOURCE="/tmp/docker-dotnet-sample-${DOTNET_APP_REVISION}/src"
DOTNET_APP_PROJECT="$DOTNET_APP_SOURCE/myWebApp.csproj"
wget -nv "https://github.com/docker/docker-dotnet-sample/archive/${DOTNET_APP_REVISION}.tar.gz" -O docker-dotnet-sample.tar.gz
tar -xzf docker-dotnet-sample.tar.gz -C /tmp
rm -f docker-dotnet-sample.tar.gz
# Retarget the pinned sample before publish so restore and build both use .NET 10.
sed -i "s|<TargetFramework>net8.0</TargetFramework>|<TargetFramework>${DOTNET_APP_FRAMEWORK}</TargetFramework>|" "$DOTNET_APP_PROJECT"
"$DOTNET_BIN" publish "$DOTNET_APP_PROJECT" --configuration Release --runtime "$DOTNET_APP_RUNTIME"
cp -a "$DOTNET_APP_SOURCE/bin/Release/$DOTNET_APP_FRAMEWORK/$DOTNET_APP_RUNTIME/publish/." "$DOTNET_APP_HOME/"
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
