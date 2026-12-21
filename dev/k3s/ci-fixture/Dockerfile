FROM rock-git-helper:local
ARG FIXTURE_REGISTRY
ENV ROCK_FIXTURE_REGISTRY=$FIXTURE_REGISTRY HOME=/tmp
COPY --from=fixture_inputs ca.crt /usr/local/share/ca-certificates/rock-dev-registry.crt
RUN update-ca-certificates
COPY --from=fixture_inputs --chmod=0555 crane /usr/local/bin/crane
COPY --from=fixture_inputs --chmod=0555 fixture-app /fixture-app
COPY --from=fixture_inputs --chmod=0555 verify /verify
RUN ln -s /verify /verify-deployment
COPY --chmod=0555 publish.sh /publish
USER 1000:1000
ENTRYPOINT ["/verify"]
