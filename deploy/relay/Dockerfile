# The build script supplies a statically linked Linux binary for this platform.
FROM scratch
COPY lever-relay /lever-relay
COPY ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --chown=65532:65532 data /var/lib/lever-relay
COPY --chown=65532:65532 tmp /tmp
COPY web /srv/web
USER 65532:65532
ENV LEVER_RELAY_DATA_DIR=/var/lib/lever-relay
EXPOSE 8090 443 8443
ENTRYPOINT ["/lever-relay"]
