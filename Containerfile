FROM docker.io/library/ubuntu:24.04

ARG DEBIAN_FRONTEND=noninteractive

COPY --from=ghcr.io/astral-sh/uv:0.13.10 /uv /uvx /usr/local/bin/

RUN apt-get update && apt-get install -y --no-install-recommends \
    # Core Chromium & ungoogled-chromium toolchain
    build-essential \
    clang \
    lld \
    llvm \
    ninja-build \
    pkg-config \
    cmake \
    bison \
    flex \
    gperf \
    yasm \
    nasm \
    perl \
    m4 \
    binutils \
    git \
    curl \
    wget \
    ca-certificates \
    xz-utils \
    zstd \
    unzip \
    zip \
    tar \
    patch \
    quilt \
    file \
    lsb-release \
    locales \
    # Chromium Linux development libraries (Ubuntu 24.04)
    libasound2-dev \
    libatk1.0-dev \
    libatk-bridge2.0-dev \
    libatspi2.0-dev \
    libbz2-dev \
    libcairo2-dev \
    libcap-dev \
    libcups2-dev \
    libcurl4-openssl-dev \
    libdbus-1-dev \
    libdrm-dev \
    libelf-dev \
    libevdev-dev \
    libexpat1-dev \
    libffi-dev \
    libfontconfig1-dev \
    libfreetype6-dev \
    libgbm-dev \
    libgl1-mesa-dev \
    libgles2-mesa-dev \
    libglib2.0-dev \
    libgtk-3-dev \
    libinput-dev \
    libjpeg-dev \
    libkrb5-dev \
    liblzma-dev \
    libnspr4-dev \
    libnss3-dev \
    libpam0g-dev \
    libpango1.0-dev \
    libpci-dev \
    libpipewire-0.3-dev \
    libpng-dev \
    libpulse-dev \
    libsecret-1-dev \
    libspa-0.2-dev \
    libspeechd-dev \
    libsqlite3-dev \
    libssl-dev \
    libudev-dev \
    libva-dev \
    libvdpau-dev \
    libvulkan-dev \
    libwayland-dev \
    libwebp-dev \
    libx11-dev \
    libx11-xcb-dev \
    libxcb1-dev \
    libxcomposite-dev \
    libxcursor-dev \
    libxdamage-dev \
    libxext-dev \
    libxfixes-dev \
    libxi-dev \
    libxkbcommon-dev \
    libxrandr-dev \
    libxrender-dev \
    libxshmfence-dev \
    libxss-dev \
    libxtst-dev \
    libxml2-dev \
    libxslt1-dev \
    uuid-dev \
    wayland-protocols \
    zlib1g-dev \
    # Branding & AppImage tooling
    librsvg2-bin \
    imagemagick \
    desktop-file-utils \
    patchelf \
    squashfs-tools \
    fuse3 \
    libfuse2t64 \
    && locale-gen en_US.UTF-8 \
    && rm -rf /var/lib/apt/lists/*

ENV LANG=C.UTF-8 \
    LC_ALL=C.UTF-8 \
    UV_PYTHON_INSTALL_DIR=/opt/uv/python \
    UV_PROJECT_ENVIRONMENT=/opt/argentum-venv \
    UV_CACHE_DIR=/tmp/uv-cache \
    UV_LINK_MODE=copy \
    UV_NO_SYNC=1 \
    PATH="/opt/argentum-venv/bin:/usr/local/bin:/usr/bin:/bin"

COPY .python-version pyproject.toml uv.lock /tmp/uv-setup/

RUN UV_NO_SYNC=0 uv sync --frozen --no-install-project --directory /tmp/uv-setup \
    && rm -rf /tmp/uv-setup /tmp/uv-cache \
    && chmod -R a+rX /opt/uv /opt/argentum-venv

ARG APPIMAGETOOL_VERSION=1.9.1
ARG APPIMAGETOOL_SHA256=ed4ce84f0d9caff66f50bcca6ff6f35aae54ce8135408b3fa33abfc3cb384eb0
RUN curl -fsSL "https://github.com/AppImage/appimagetool/releases/download/${APPIMAGETOOL_VERSION}/appimagetool-x86_64.AppImage" -o /tmp/appimagetool.AppImage \
    && echo "${APPIMAGETOOL_SHA256}  /tmp/appimagetool.AppImage" | sha256sum -c - \
    && chmod +x /tmp/appimagetool.AppImage \
    && cd /opt && /tmp/appimagetool.AppImage --appimage-extract \
    && mv /opt/squashfs-root /opt/appimagetool \
    && ln -s /opt/appimagetool/AppRun /usr/local/bin/appimagetool \
    && rm -f /tmp/appimagetool.AppImage \
    && chmod -R a+rX /opt/appimagetool

ARG APPIMAGE_RUNTIME_SHA256=617aa77314d57c8b8e4fae9c3f0b35af7b30d5529cb69e98f64f92510ed98a46
RUN curl -fsSL "https://github.com/AppImage/type2-runtime/releases/download/continuous/runtime-x86_64" -o /opt/appimagetool/runtime-x86_64 \
    && echo "${APPIMAGE_RUNTIME_SHA256}  /opt/appimagetool/runtime-x86_64" | sha256sum -c - \
    && chmod 0644 /opt/appimagetool/runtime-x86_64

# Additional Chromium Linux build tools and Node.js 24 (layered after base apt cache)
RUN apt-get update && apt-get install -y --no-install-recommends \
    gnupg \
    golang-go \
    clang-format \
    rsync \
    gsettings-desktop-schemas-dev \
    qtbase5-dev \
    libusb-1.0-0-dev \
    libxt-dev \
    libegl1-mesa-dev \
    libxcb-dri3-dev \
    xcb-proto \
    python3-xcbgen \
    && mkdir -p /etc/apt/keyrings \
    && curl -fsSL https://deb.nodesource.com/gpgkey/nodesource-repo.gpg.key | gpg --dearmor -o /etc/apt/keyrings/nodesource.gpg \
    && echo "deb [signed-by=/etc/apt/keyrings/nodesource.gpg] https://deb.nodesource.com/node_24.x nodistro main" > /etc/apt/sources.list.d/nodesource.list \
    && apt-get update && apt-get install -y --no-install-recommends nodejs \
    && npm install -g --allow-scripts=esbuild typescript esbuild \
    && { [ -e /usr/bin/esbuild ] || ln -s "$(command -v esbuild)" /usr/bin/esbuild; } \
    && { [ -e /usr/bin/tsc ] || ln -s "$(command -v tsc)" /usr/bin/tsc; } \
    && mkdir -p /usr/lib/node_modules \
    && if [ ! -e /usr/lib/node_modules/esbuild ]; then ln -s "$(npm root -g)/esbuild" /usr/lib/node_modules/esbuild; fi \
    && rm -rf /var/lib/apt/lists/* /root/.npm

ENV GOPATH=/tmp/go \
    GOCACHE=/tmp/go-build-cache

ARG GO_VERSION=1.26.12
ARG GO_SHA256=625e6b3f7170876645a980a9c5813c1bba8b3182ba2d06f002b8dcbb599b9f1f
RUN curl -fsSL "https://go.dev/dl/go${GO_VERSION}.linux-amd64.tar.gz" -o /tmp/go.tar.gz \
    && echo "${GO_SHA256}  /tmp/go.tar.gz" | sha256sum -c - \
    && rm -rf /usr/local/go \
    && tar -C /usr/local -xzf /tmp/go.tar.gz \
    && ln -sf /usr/local/go/bin/go /usr/bin/go \
    && ln -sf /usr/local/go/bin/gofmt /usr/bin/gofmt \
    && rm -f /tmp/go.tar.gz

WORKDIR /workspace
CMD ["/bin/bash"]

