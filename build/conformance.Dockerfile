# Offline conformance runner. Same binary locally (podman run) and in CI.
ARG TERRAFORM_VERSION=1.15.4

FROM registry.access.redhat.com/ubi9/go-toolset:1.26.10-1793736700 AS builder
USER root
WORKDIR /src
COPY . .
RUN go build -o /usr/local/bin/conformance ./conformance/cmd/conformance

FROM registry.access.redhat.com/ubi9/go-toolset:1.26.10-1793736700
USER root
ARG TERRAFORM_VERSION
# renovate: datasource=github-releases depName=hashicorp/terraform
ENV GOTOOLCHAIN=auto
RUN dnf install -y --setopt=install_weak_deps=False --nodocs \
        yum-utils jq git make findutils && \
    yum-config-manager --add-repo https://rpm.releases.hashicorp.com/RHEL/hashicorp.repo && \
    dnf -y install "terraform-${TERRAFORM_VERSION}" && \
    dnf clean all && terraform version
COPY --from=builder /usr/local/bin/conformance /usr/local/bin/conformance
COPY conformance/ /opt/conformance/
# Pre-mirror every baseline provider version so tier 1 needs no network at run time.
RUN mkdir -p /opt/tf-mirror && \
    for v in $(grep -oE '[0-9]+\.[0-9]+\.[0-9]+' /opt/conformance/versions.yaml); do \
      d=$(mktemp -d) && \
      printf 'terraform {\n  required_providers {\n    rhcs = {\n      source  = "terraform-redhat/rhcs"\n      version = "%s"\n    }\n  }\n}\n' "$v" > "$d/main.tf" && \
      (cd "$d" && terraform providers mirror -platform=linux_amd64 /opt/tf-mirror) && \
      rm -rf "$d"; \
    done && \
    du -sh /opt/tf-mirror
COPY build/conformance-terraformrc /opt/tf-mirror.rc
ENV TF_CLI_CONFIG_FILE=/opt/tf-mirror.rc
ENV HOME=/home/conformance
RUN mkdir -p /home/conformance && chgrp -R 0 /home/conformance /opt/tf-mirror && chmod -R g+rwX /home/conformance /opt/tf-mirror
WORKDIR /home/conformance
ENTRYPOINT ["conformance"]
