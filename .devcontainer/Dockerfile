# ------------------------------------------------------------
# Base image – official Go (security‑maintained)
# ------------------------------------------------------------
FROM docker.io/library/golang:1.27.5

# ------------------------------------------------------------
# Args/Variables
# ------------------------------------------------------------
ARG USERNAME=rpmguard
ARG USER_UID=1000
ARG USER_GID=$USER_UID

# ------------------------------------------------------------
# Install any & all packages in one action 
# ------------------------------------------------------------
RUN apt-get update \
    && apt-get install -y --no-install-recommends \
        bash less man nano sudo towncrier tree \
    && rm -rf /var/lib/apt/lists/* 

# Reasoning:
    # bash = interactive dev work
    # less = interactive dev work
    # man = manual pages
    # nano = git commit editor
    # sudo = changes while developing
    # towncrier = changelog tool
    # tree = documentation & dev work

# ------------------------------------------------------------
# golangci-lint (pinned release binary, checksum-verified).
# Bump the version and both checksums together, from
# https://github.com/golangci/golangci-lint/releases
# ------------------------------------------------------------
ARG GOLANGCI_LINT_VERSION=2.16.0
ARG GOLANGCI_LINT_SHA256_AMD64=9bb2f6f4a1d527a30f4dbf185efcb6435e86578f3bef62eb0a476467ca15e758
ARG GOLANGCI_LINT_SHA256_ARM64=528fd13315d32c624407cbd1f8e0193cbb469c3911ff5c998fbc5a40091e1066
RUN set -eux; \
    arch="$(dpkg --print-architecture)"; \
    case "$arch" in \
        amd64) sum="$GOLANGCI_LINT_SHA256_AMD64" ;; \
        arm64) sum="$GOLANGCI_LINT_SHA256_ARM64" ;; \
        *) echo "unsupported architecture: $arch" >&2; exit 1 ;; \
    esac; \
    name="golangci-lint-${GOLANGCI_LINT_VERSION}-linux-${arch}"; \
    curl -fsSL -o /tmp/gl.tar.gz \
        "https://github.com/golangci/golangci-lint/releases/download/v${GOLANGCI_LINT_VERSION}/${name}.tar.gz"; \
    echo "${sum}  /tmp/gl.tar.gz" | sha256sum -c -; \
    tar -xzf /tmp/gl.tar.gz -C /tmp; \
    install -m 0755 "/tmp/${name}/golangci-lint" /usr/local/bin/golangci-lint; \
    rm -rf /tmp/gl.tar.gz "/tmp/${name}"; \
    golangci-lint version

# ------------------------------------------------------------
# Give the $USERNAME password‑less sudo. 
# Use bash over dash (default) for interactive features:
# History (up arrow), auto-complete (tab), color, etc
# ------------------------------------------------------------
RUN groupadd --gid $USER_GID $USERNAME \
    && useradd --uid $USER_UID --gid $USER_GID -m -s /bin/bash $USERNAME \
    && echo "$USERNAME ALL=(ALL) NOPASSWD:ALL" > /etc/sudoers.d/$USERNAME \
    && chmod 0440 /etc/sudoers.d/$USERNAME

# ------------------------------------------------------------
# Working directory for the source code (will be bind‑mounted)
# ------------------------------------------------------------
WORKDIR /workspace

# ------------------------------------------------------------
# Declare that the container expects a volume at the user home.
# This is only documentation – the actual named volume is attached
# via devcontainer.json.  Declaring it here prevents Docker from
# creating an anonymous volume if the container is started without
# the explicit -v flag.
# ------------------------------------------------------------
VOLUME ["/home/$USERNAME"]

# ------------------------------------------------------------
# Switch to the non‑root user for everything that runs later
# ------------------------------------------------------------
USER $USERNAME

# Keep the container alive so VS Code can attach
CMD ["sleep", "infinity"]
