# Deploying rap-openshell

Build the image from the repository root and push it to a registry your cluster
can pull from. Both stages use images from the
[Red Hat Hardened Images catalog](https://images.redhat.com/). The image includes
the CLI and SigV4 callback support.

```sh
podman build -t registry.example.com/tools/rap-openshell:0.1.0 .
podman push registry.example.com/tools/rap-openshell:0.1.0
```

Both layouts need a Kubernetes Secret named `openshell-gateway` in the workload
namespace. Supply an OpenShell gateway URL as `endpoint` and its OIDC bearer
token as `token`. Use the gateway's HTTPS endpoint and grant the token access to
the sandbox workspace. Set `OPENSHELL_WORKSPACE` on the RAP container to select
a workspace other than `default`. The endpoint/token mode uses a static token.
Update the Secret and restart the workload when rotating it.

Both layouts run one replica with a `Recreate` rollout and a persistent journal.
The journal has a single writer. Use a dedicated journal and OpenShell workspace
per deployment if the layouts run concurrently. Plan for interrupted
invocations during restarts. Completed results that are still pending delivery
are retried from the journal.

## Standalone deployment

Use the [standalone base](standalone) when the agent and RAP server have separate
lifecycles. The base creates a Deployment, a ClusterIP Service, and a PVC. Add a
Secret named `rap-openshell-auth` with a nonempty `bearer-token` key and configure
the RAP client to send that token on tool requests.

Create an overlay, for example in `deploy/standalone-site`, and set the image,
the HTTPS URL agents use to reach the RAP server, and the hostname of the
agent's HTTPS callback endpoint.

```yaml
apiVersion: kustomize.config.k8s.io/v1beta1
kind: Kustomization
resources:
  - ../standalone
images:
  - name: localhost/rap-openshell
    newName: registry.example.com/tools/rap-openshell
    newTag: 0.1.0
configMapGenerator:
  - name: rap-openshell
    behavior: merge
    literals:
      - RAP_OPENSHELL_BASE_URL=https://rap.example.com
      - RAP_CALLBACK_HOST=agent.example.com
```

Apply it with `kubectl apply -k deploy/standalone-site` or
`oc apply -k deploy/standalone-site`. Terminate TLS at your ingress, OpenShift
Route, or mesh and forward to the `rap-openshell` Service on port 3001. Keep the
Service reachable only by trusted cluster workloads or the TLS proxy. The RAP
container serves HTTP behind that proxy. Register the HTTPS base URL as the
agent's RAP tool server. For multiple callback hosts, add one
`--callback-allowed-host` argument per additional host to the container args.

## Sidecar in an existing agent Deployment

Use the [sidecar component](sidecar) for one dedicated agent Deployment that
shares the RAP server's lifecycle. Add the label
`rap-openshell-sidecar: enabled` to the Deployment's **metadata** and reference
the component from the agent's Kustomization. For example, from
`deploy/agent-site`:

```yaml
apiVersion: kustomize.config.k8s.io/v1beta1
kind: Kustomization
resources:
  - agent-deployment.yaml
components:
  - ../sidecar
images:
  - name: localhost/rap-openshell
    newName: registry.example.com/tools/rap-openshell
    newTag: 0.1.0
```

Select one Deployment per namespace with this component. It mounts a dedicated
PVC in the RAP container and sets the agent Deployment to one replica with a
`Recreate` strategy. Configure the agent to register
`http://127.0.0.1:3001`, retry discovery until the sidecar is up, and advertise
a callback URL on `127.0.0.1` or `localhost`. Both containers share the pod
network, so the component creates no Service and the RAP listener accepts
loopback requests. Use this layout for containers within the same trust
boundary.

## OpenShift and volume permissions

The RAP container runs without elevated privileges on a read-only root
filesystem. It specifies no fixed UID or supplemental group in either
manifest. On OpenShift, let the `restricted-v2` SCC assign IDs. The agent and
any other containers in a sidecar pod must also satisfy the SCC. Use a StorageClass
whose volume driver honors the assigned `fsGroup`.
[OpenShift SCC documentation](https://docs.redhat.com/en/documentation/openshift_container_platform/4.22/html/authentication_and_authorization/managing-pod-security-policies)

On Kubernetes installations that do not assign an `fsGroup` automatically,
set a pod-level `spec.template.spec.securityContext.fsGroup` in your overlay or
provision a journal volume writable by the container's group. Choose a group
permitted by your cluster and shared by the volume. The journal mount is the
RAP container's writable state directory.
