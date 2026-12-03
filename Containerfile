FROM registry.access.redhat.com/hi/rust:latest-builder AS build

USER 0
WORKDIR /src
COPY Cargo.toml Cargo.lock ./
COPY crates/ crates/
RUN CARGO_NET_GIT_FETCH_WITH_CLI=true cargo build --release --locked \
      --package rap-openshell --bin rap-openshell --features cli,sigv4 && \
    install -D -m 0755 target/release/rap-openshell /out/rap-openshell && \
    install -d -m 0770 -o 65532 -g 0 /out/state

FROM registry.access.redhat.com/hi/core-runtime:latest

COPY --from=build /out/rap-openshell /usr/local/bin/rap-openshell
COPY --from=build --chown=65532:0 /out/state /var/lib/rap-openshell
ENV RAP_OPENSHELL_JOURNAL=/var/lib/rap-openshell/journal.jsonl
USER 65532:0
EXPOSE 3001
ENTRYPOINT ["/usr/local/bin/rap-openshell"]
CMD ["serve"]
