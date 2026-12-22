FROM golang:1.27.5-trixie@sha256:9e90ede802d84ae4c908cea5ebd9751386bd5c925d94e51c45b38844341e4e50

RUN apt-get update \
    && apt-get install -y --no-install-recommends less python3-venv shellcheck \
    && rm -rf /var/lib/apt/lists/*

RUN python3 -m venv /opt/tools \
    && /opt/tools/bin/pip install --no-cache-dir pre-commit==4.7.0 rust-just==1.60.0 \
    && ln -s /opt/tools/bin/pre-commit /opt/tools/bin/just /usr/local/bin/

RUN export GOBIN=/usr/local/bin GOPATH=/tmp/go GOCACHE=/tmp/go-build \
    && go install github.com/zricethezav/gitleaks/v8@v8.30.1 \
    && go install golang.org/x/vuln/cmd/govulncheck@v1.11.0 \
    && go install github.com/rhysd/actionlint/cmd/actionlint@v1.7.12 \
    && chmod -R u+w /tmp/go && rm -rf /tmp/go /tmp/go-build

# The cache directory must exist with this owner, because Docker copies its
# ownership to the named volume mounted there.
RUN useradd --create-home --uid 1000 --shell /bin/bash dev \
    && install -d -o dev -g dev /home/dev/.cache
ENV GOMODCACHE=/home/dev/.cache/go-mod

USER dev
