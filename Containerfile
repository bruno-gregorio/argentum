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

WORKDIR /workspace
CMD ["/bin/bash"]

