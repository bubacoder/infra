Gitea Runner (formerly act_runner) is the official runner for Gitea Actions.
It connects to a Gitea instance and executes CI/CD workflows in isolated Docker containers,
supporting three modes: host-level execution, Docker (bind-mounting the host Docker socket),
and Docker-in-Docker (DinD) for full isolation.

Registration:
1. Navigate to Gitea Admin → Actions → Runners → Create Runner
2. Save the registration token in an owner-private file and reference it as
   `GITEA_RUNNER_REGISTRATION_TOKEN` under `secrets` for `dev/gitea-act-runner`
   in `config/profiles/<host>/services.yaml`.
3. The runner auto-registers on first start using this token; the resulting .runner file
   persists in the /data volume and is used for all subsequent connections
4. To re-register (e.g. after token rotation), stop the container, delete the
   ${DOCKER_VOLUMES}/act-runner/.runner file, and restart

TODO: Pin to a specific version tag instead of 2.0.0 for production stability
TODO: Use the dind-rootless flavour for production deployments requiring job isolation
TODO: Configure a shared external cache server across multiple runners to avoid rebuilding on each runner
TODO: Mount runner images from a local registry or mirror to avoid rate limits on Docker Hub
TODO: Configure container.valid_volumes to restrict which host paths job containers can mount
TODO: Join Traefik to the dev-act-runner network in docker/core/traefik/traefik.yaml if a web UI is added

## Deployment identity

Manage this stack as `dev/gitea-act-runner`, using `gitea-act-runner.yaml` and
the host services manifest. Its Compose project is
`gitea-act-runner`; its service and container remain `act-runner`. Retain
`${DOCKER_VOLUMES}/act-runner` and the `dev-act-runner` network to preserve its
registration and job environment.

## References

- Home: [gitea/runner: Official runner for Gitea - runner - Gitea: Git with a cup of tea](https://gitea.com/gitea/runner)
- Source: [gitea/runner: Official runner for Gitea - runner - Gitea: Git with a cup of tea](https://gitea.com/gitea/runner)
- Docs: [Gitea Runner | Gitea Documentation](https://docs.gitea.com/usage/actions/act-runner)
- Install instructions URL: [Gitea Runner | Gitea Documentation](https://docs.gitea.com/usage/actions/act-runner)
- Compose: [Gitea Runner | Gitea Documentation](https://docs.gitea.com/usage/actions/act-runner)
