#!/usr/bin/env python3
"""What the Helm chart renders, and refuses to render, for values a test set
does not cover.

  python3 tests/chart/chart_render_test.py        (helm on PATH; CI's `chart` job)

Every case reads the RENDERED objects (or helm's refusal), never the template
source. HELM and CHART override the helm binary and the chart directory, and
RELEASE_BUILD the release script, so the same cases can be run against an older
copy of the chart (that is how each was shown to fail before its fix).
"""
import os
import shutil
import subprocess
import tempfile
import unittest

import yaml

ROOT = os.path.abspath(os.path.join(os.path.dirname(__file__), "..", ".."))
HELM = os.environ.get("HELM", "helm")
CHART = os.environ.get("CHART", os.path.join(ROOT, "charts", "muster"))
RELEASE_BUILD = os.environ.get("RELEASE_BUILD", os.path.join(ROOT, "scripts", "release-build.sh"))

# The agent plane's smallest valid values.
AGENTS = ["agents.enabled=true", "agents.gatewayImage.repository=registry.example.com/agent"]


def helm(sets=(), files=(), strings=()):
    """Render the chart; returns (returncode, objects, stderr)."""
    cmd = [HELM, "template", "t", CHART, "-n", "muster", "--set", "image.tag=1.2.3"]
    for f in files:
        cmd += ["-f", os.path.join(CHART, "ci", f) if not os.path.isabs(f) else f]
    for s in sets:
        cmd += ["--set", s]
    for s in strings:
        cmd += ["--set-string", s]
    p = subprocess.run(cmd, capture_output=True, text=True)
    objs = [d for d in yaml.safe_load_all(p.stdout) if d] if p.returncode == 0 else []
    return p.returncode, objs, p.stderr


def render(case, **kw):
    rc, objs, err = helm(**kw)
    if rc != 0:
        case.fail(f"the chart refused to render {kw}: {err}")
    if not objs:
        case.fail(f"instrument check: {kw} rendered no object")
    return objs


def refused(case, needle, **kw):
    rc, _, err = helm(**kw)
    case.assertNotEqual(rc, 0, f"{kw} rendered; it must be refused (naming {needle!r})")
    case.assertIn(needle, err, f"{kw} was refused, but not for {needle!r}: {err}")


def kinds(objs, kind):
    return [o for o in objs if o["kind"] == kind]


def server_env(objs):
    deps = [o for o in kinds(objs, "Deployment")
            if o["metadata"]["labels"].get("app.kubernetes.io/component") == "server"]
    assert len(deps) == 1, f"want one server Deployment, found {len(deps)}"
    c = [c for c in deps[0]["spec"]["template"]["spec"]["containers"] if c["name"] == "muster"][0]
    return {e["name"]: e for e in c.get("env") or []}


def secret_refs(objs):
    """Every Secret name any rendered pod reads (env, envFrom)."""
    out = set()
    for o in objs:
        spec = (((o.get("spec") or {}).get("template") or {}).get("spec")) or {}
        for c in (spec.get("containers") or []) + (spec.get("initContainers") or []):
            for e in c.get("env") or []:
                ref = (e.get("valueFrom") or {}).get("secretKeyRef")
                if ref:
                    out.add(ref["name"])
            for e in c.get("envFrom") or []:
                if "secretRef" in e:
                    out.add(e["secretRef"]["name"])
    return out


class Preview(unittest.TestCase):
    """The preview gateway is not in the chart (v1): its values are refused and
    nothing renders it."""

    def test_preview_values_are_refused(self):
        # A COMPLETE preview configuration (one the chart with the gateway
        # rendered), so the refusal is the schema's, not a missing value's.
        refused(self, "additional properties 'preview' not allowed",
                sets=["plugins=true", "publicUrl=https://muster.example.com", "preview.enabled=true", "preview.domain=preview.example.com",
                      "preview.pluginTokensSecret=preview-tokens"])

    def test_no_value_set_renders_a_preview_object(self):
        for f in sorted(os.listdir(os.path.join(CHART, "ci"))):
            text = yaml.safe_dump_all(render(self, files=[f]))
            for word in ("muster-preview", "PREVIEW_", "MUSTER_PLUGIN_ORIGINS"):
                self.assertNotIn(word, text, f"ci/{f} renders {word}")


class BundledServiceSwitches(unittest.TestCase):
    """The bundled store and STT run on attachments/dictation alone; the dead
    s3.enabled / stt.enabled switches are refused, not silently ignored."""

    def test_dead_switches_are_refused(self):
        refused(self, "at '/s3': additional properties 'enabled' not allowed", sets=["s3.enabled=true"])
        refused(self, "at '/stt': additional properties 'enabled' not allowed", sets=["stt.enabled=true"])

    def test_the_bundles_follow_their_feature(self):
        # Positive control: the features that DO switch them render them.
        objs = render(self, sets=["attachments.enabled=true", "dictation.enabled=true"])
        names = {o["metadata"]["name"] for o in objs}
        self.assertIn("t-muster-s3", names)
        self.assertIn("t-muster-stt", names)
        names = {o["metadata"]["name"] for o in render(self)}
        self.assertNotIn("t-muster-s3", names)
        self.assertNotIn("t-muster-stt", names)


class ClientTopology(unittest.TestCase):
    """clientAddress: gotrue mode must declare the topology (trusted proxies
    with a header, or directClients); the two contradict each other; the header
    is accepted in any case, as the server accepts it."""

    gotrue = ["auth.mode=gotrue", "publicUrl=https://muster.example.com", "gotrue.enabled=true"]
    proxy = ["clientAddress.trustedProxies[0]=192.0.2.0/24", "clientAddress.header=x-forwarded-for"]

    def test_gotrue_without_a_topology_is_refused(self):
        refused(self, "client topology declared", sets=self.gotrue)

    def test_gotrue_with_either_renders(self):
        env = server_env(render(self, sets=self.gotrue + ["clientAddress.directClients=true"]))
        self.assertEqual(env["MUSTER_DIRECT_CLIENTS"]["value"], "1")
        self.assertNotIn("MUSTER_TRUSTED_PROXIES", env)
        env = server_env(render(self, sets=self.gotrue + self.proxy))
        self.assertEqual(env["MUSTER_TRUSTED_PROXIES"]["value"], "192.0.2.0/24")
        self.assertEqual(env["MUSTER_CLIENT_IP_HEADER"]["value"], "x-forwarded-for")
        self.assertNotIn("MUSTER_DIRECT_CLIENTS", env)

    def test_both_are_refused_in_any_mode(self):
        refused(self, "keep the one that is true", sets=self.proxy + ["clientAddress.directClients=true"])

    def test_password_mode_needs_neither(self):
        env = server_env(render(self))
        self.assertNotIn("MUSTER_DIRECT_CLIENTS", env)
        self.assertNotIn("MUSTER_TRUSTED_PROXIES", env)

    def test_an_unknown_header_is_refused(self):
        refused(self, "does not match pattern", sets=["clientAddress.trustedProxies[0]=192.0.2.0/24", "clientAddress.header=Forwarded"])


class GoTrueOfYourOwn(unittest.TestCase):
    """auth.mode=gotrue without the bundled GoTrue must name a GoTrue and its
    JWT secret; otherwise the server would point at a GoTrue that does not run."""

    base = ["auth.mode=gotrue", "publicUrl=https://muster.example.com", "clientAddress.directClients=true"]

    def test_no_url_is_refused(self):
        refused(self, "gotrue.url", sets=self.base)
        refused(self, "gotrue.url", sets=self.base + ["gotrue.existingSecret=mine"])

    def test_no_secret_is_refused(self):
        refused(self, "gotrue.existingSecret", sets=self.base + ["gotrue.url=https://auth.example.com"])

    def test_both_render_and_are_used(self):
        env = server_env(render(self, sets=self.base + ["gotrue.url=https://auth.example.com", "gotrue.existingSecret=mine"]))
        self.assertEqual(env["MUSTER_GOTRUE_URL"]["value"], "https://auth.example.com")
        self.assertEqual(env["MUSTER_GOTRUE_JWT_SECRET"]["valueFrom"]["secretKeyRef"]["name"], "mine")

    def test_the_bundled_one_needs_neither(self):
        env = server_env(render(self, sets=self.base + ["gotrue.enabled=true"]))
        self.assertEqual(env["MUSTER_GOTRUE_URL"]["value"], "http://t-muster-gotrue:9999")


class SingleSignOn(unittest.TestCase):
    """oidc: refused unless the server could boot it (gotrue mode, the
    connector key, an https publicUrl, the issuer, client, role and the
    client secret's Secret); rendered, the secret comes from that Secret."""

    base = ["auth.mode=gotrue", "publicUrl=https://muster.example.com", "gotrue.enabled=true",
            "clientAddress.directClients=true", "connectors.enabled=true", "oidc.enabled=true",
            "oidc.issuer=https://idp.example.com", "oidc.clientId=muster", "oidc.requiredRole=staff",
            "oidc.existingSecret=muster-oidc"]

    def without(self, prefix):
        return [s for s in self.base if not s.startswith(prefix)]

    def test_it_renders_and_reads_the_secret(self):
        env = server_env(render(self, sets=self.base + ["oidc.label=Example ID"]))
        self.assertEqual(env["MUSTER_OIDC_ISSUER"]["value"], "https://idp.example.com")
        self.assertEqual(env["MUSTER_OIDC_REQUIRED_ROLE"]["value"], "staff")
        self.assertEqual(env["MUSTER_OIDC_LABEL"]["value"], "Example ID")
        self.assertNotIn("MUSTER_OIDC_ROLES_CLAIM", env)
        ref = env["MUSTER_OIDC_CLIENT_SECRET"]["valueFrom"]["secretKeyRef"]
        self.assertEqual((ref["name"], ref["key"]), ("muster-oidc", "MUSTER_OIDC_CLIENT_SECRET"))

    def test_off_renders_nothing(self):
        env = server_env(render(self, sets=self.without("oidc.enabled")))
        self.assertFalse([k for k in env if k.startswith("MUSTER_OIDC_")])

    def test_each_precondition_is_refused(self):
        refused(self, "auth.mode=gotrue", sets=[s for s in self.base if not s.startswith(("auth.mode", "gotrue.", "clientAddress"))])
        refused(self, "connectors.enabled", sets=self.without("connectors.enabled"))
        refused(self, "oidc.issuer", sets=self.without("oidc.issuer"))
        refused(self, "oidc.clientId", sets=self.without("oidc.clientId"))
        refused(self, "oidc.requiredRole", sets=self.without("oidc.requiredRole"))
        refused(self, "oidc.existingSecret", sets=self.without("oidc.existingSecret"))


class SecretsGenerateFalse(unittest.TestCase):
    """secrets.generate=false: no Secret is made, nothing reads one, and a
    feature that is on without its existingSecret is refused by name."""

    def test_every_secret_yours_renders_no_generated_secret(self):
        objs = render(self, files=["own-secrets.yaml"])
        self.assertEqual([o["metadata"]["name"] for o in kinds(objs, "Secret")], [])
        refs = secret_refs(objs)
        self.assertNotIn("t-muster-generated", refs)
        # Positive control: the pods DO read Secrets, the user's.
        self.assertTrue({"muster-auth", "muster-postgres", "muster-push", "muster-gotrue"} <= refs, refs)

    def test_a_missing_one_is_named(self):
        refused(self, "push.existingSecret", files=["own-secrets.yaml"], sets=["push.existingSecret="])
        refused(self, "postgres.existingSecret", files=["own-secrets.yaml"], sets=["postgres.existingSecret="])
        refused(self, "auth.existingSecret", files=["own-secrets.yaml"], sets=["auth.existingSecret="])

    def test_bundled_gotrue_reads_its_database_password_from_yours(self):
        objs = render(self, files=["own-secrets.yaml"], sets=["gotrue.enabled=true", "gotrue.url="])
        refs = secret_refs([o for o in objs if o["metadata"]["name"] == "t-muster-gotrue"])
        self.assertEqual(refs, {"muster-gotrue", "muster-postgres"})

    def test_generate_true_makes_one(self):
        # Positive control: the default does make the Secret.
        objs = render(self)
        self.assertEqual([o["metadata"]["name"] for o in kinds(objs, "Secret")], ["t-muster-generated"])


class AgentRBAC(unittest.TestCase):
    """Least-privilege RBAC and its admission policy are the default; the wide
    layout is opt-in and grants no `list` on namespaces."""

    def test_default_is_least_privilege_with_the_policy(self):
        objs = render(self, sets=AGENTS)
        self.assertIn("MUSTER_AGENT_NAMESPACE_CLUSTERROLE", server_env(objs))
        vaps = kinds(objs, "ValidatingAdmissionPolicy")
        self.assertEqual(len(vaps), 1)
        self.assertEqual(len(kinds(objs, "ValidatingAdmissionPolicyBinding")), 1)
        spec = vaps[0]["spec"]
        rules = {(tuple(r["resources"]), tuple(r["operations"])) for r in spec["matchConstraints"]["resourceRules"]}
        self.assertEqual(rules, {(("namespaces",), ("CREATE", "DELETE")),
                                 (("rolebindings",), ("CREATE", "UPDATE", "DELETE"))})
        exprs = [v["expression"] for v in spec["validations"]]
        self.assertIn('request.resource.resource != "namespaces" || request.name.startsWith("muster-agent-")', exprs)
        self.assertIn('request.resource.resource != "rolebindings" || request.namespace.startsWith("muster-agent-")', exprs)
        self.assertEqual(spec["matchConditions"][0]["expression"],
                         'request.userInfo.username == "system:serviceaccount:muster:t-muster"')

    def test_the_policy_follows_the_prefix(self):
        objs = render(self, sets=AGENTS + ["agents.namespacePrefix=team-x-"])
        exprs = " ".join(v["expression"] for v in kinds(objs, "ValidatingAdmissionPolicy")[0]["spec"]["validations"])
        self.assertIn('startsWith("team-x-")', exprs)
        self.assertNotIn("muster-agent-", exprs)

    def test_the_policy_can_be_turned_off(self):
        objs = render(self, sets=AGENTS + ["agents.rbac.admissionPolicy.enabled=false"])
        self.assertEqual(kinds(objs, "ValidatingAdmissionPolicy"), [])

    def test_cluster_wide_is_opt_in_and_lists_no_namespaces(self):
        objs = render(self, sets=AGENTS + ["agents.rbac.layout=cluster-wide"])
        self.assertNotIn("MUSTER_AGENT_NAMESPACE_CLUSTERROLE", server_env(objs))
        ns_rules = [r for o in kinds(objs, "ClusterRole") for r in o["rules"] if "namespaces" in r["resources"]]
        self.assertEqual([sorted(r["verbs"]) for r in ns_rules], [["create", "delete", "get"]])
        self.assertEqual(len(kinds(objs, "ValidatingAdmissionPolicy")), 1, "the policy is on in this layout too")

    def test_the_old_layout_name_is_refused(self):
        refused(self, "layout", sets=AGENTS + ["agents.rbac.layout=default"])


class AgentKubeQPS(unittest.TestCase):
    """agents.kubeQPS reaches the server as MUSTER_AGENT_KUBE_QPS; unset (0)
    sets nothing, so the server's own default applies."""

    def test_set_reaches_the_server(self):
        env = server_env(render(self, sets=AGENTS + ["agents.kubeQPS=80"]))
        self.assertEqual(env.get("MUSTER_AGENT_KUBE_QPS", {}).get("value"), "80")

    def test_unset_sets_nothing(self):
        env = server_env(render(self, sets=AGENTS))
        self.assertIn("MUSTER_AGENT_NAMESPACE_CLUSTERROLE", env, "instrument check: the kubernetes env block rendered")
        self.assertNotIn("MUSTER_AGENT_KUBE_QPS", env)

    def test_out_of_range_is_refused(self):
        refused(self, "kubeQPS", sets=AGENTS + ["agents.kubeQPS=5000"])


def install_notes(case, sets=()):
    """The NOTES an install prints, rendered with `helm template` (no cluster:
    `helm install --dry-run` asks one for its version). A copy of the chart has
    NOTES.txt wrapped in a define and emitted as a ConfigMap's one value."""
    with tempfile.TemporaryDirectory() as d:
        chart = os.path.join(d, "muster")
        shutil.copytree(CHART, chart)
        tdir = os.path.join(chart, "templates")
        with open(os.path.join(tdir, "NOTES.txt")) as f:
            body = f.read()
        os.remove(os.path.join(tdir, "NOTES.txt"))
        with open(os.path.join(tdir, "_notes_under_test.tpl"), "w") as f:
            f.write('{{- define "notes-under-test" -}}\n' + body + '\n{{- end -}}\n')
        with open(os.path.join(tdir, "notes-under-test.yaml"), "w") as f:
            f.write('apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: notes-under-test\n'
                    'data:\n  notes: {{ include "notes-under-test" . | toJson }}\n')
        cmd = [HELM, "template", "t", chart, "-n", "muster", "--set-string", "image.tag=1.2.3",
               "--show-only", "templates/notes-under-test.yaml"]
        for s in sets:
            cmd += ["--set", s]
        p = subprocess.run(cmd, capture_output=True, text=True)
    if p.returncode != 0:
        case.fail(f"helm template refused {sets}: {p.stderr}")
    notes = yaml.safe_load(p.stdout)["data"]["notes"]
    case.assertIn("is installed as t-muster", notes, "instrument check: the NOTES did not render")
    return notes


def published_ports(objs):
    """The ledger of what a rendering publishes beyond the cluster: every
    server container port an Ingress, an HTTPRoute or a NodePort/LoadBalancer
    Service reaches, as (via, container port number), plus any hostPort.

    Each route is followed to the NUMBER the container listens on (Service
    port -> targetPort -> the Deployment's named containerPort), so a renamed
    or renumbered port cannot hide the machine port behind another name."""
    deps = [o for o in kinds(objs, "Deployment")
            if o["metadata"]["labels"].get("app.kubernetes.io/component") == "server"]
    assert len(deps) == 1, f"want one server Deployment, found {len(deps)}"
    pod = deps[0]["spec"]["template"]["spec"]
    container_ports = {}
    out = set()
    for o in objs:
        spec = ((o.get("spec") or {}).get("template") or {}).get("spec") or {}
        if spec.get("hostNetwork"):
            out.add((f"hostNetwork {o['kind']}/{o['metadata']['name']}", "all"))
        for c in (spec.get("containers") or []) + (spec.get("initContainers") or []):
            for p in c.get("ports") or []:
                if p.get("hostPort"):
                    out.add((f"hostPort {o['metadata']['name']}", p["containerPort"]))
    for c in pod["containers"]:
        for p in c.get("ports") or []:
            container_ports[p["name"]] = p["containerPort"]
            container_ports[p["containerPort"]] = p["containerPort"]
    services = {o["metadata"]["name"]: o for o in kinds(objs, "Service")}

    def server_service(name):
        s = services[name]
        sel = s["spec"].get("selector") or {}
        return sel.get("app.kubernetes.io/component") == "server" or sel == deps[0]["spec"]["selector"]["matchLabels"]

    def target(svc_name, port):
        """The container port a Service port (by name or number) reaches."""
        for p in services[svc_name]["spec"]["ports"]:
            if port in (p.get("name"), p["port"]):
                tp = p.get("targetPort", p["port"])
                if tp not in container_ports:
                    raise AssertionError(f"Service {svc_name} port {port!r} targets {tp!r}, which the server container does not listen on")
                return container_ports[tp]
        raise AssertionError(f"Service {svc_name} has no port {port!r}")

    for ing in kinds(objs, "Ingress"):
        dflt = (ing["spec"].get("defaultBackend") or {}).get("service")
        if dflt:
            out.add(("Ingress default", target(dflt["name"], dflt["port"].get("name") or dflt["port"].get("number"))))
        for rule in ing["spec"].get("rules") or []:
            for path in rule["http"]["paths"]:
                b = path["backend"]["service"]
                out.add(("Ingress", target(b["name"], b["port"].get("name") or b["port"].get("number"))))
    for route in kinds(objs, "HTTPRoute"):
        for rule in route["spec"]["rules"]:
            for ref in rule["backendRefs"]:
                out.add(("HTTPRoute", target(ref["name"], ref["port"])))
    for name, s in services.items():
        if s["spec"].get("type", "ClusterIP") in ("NodePort", "LoadBalancer"):
            if not server_service(name):
                out.update((f"{s['spec']['type']} {name}", p["port"]) for p in s["spec"]["ports"])
                continue
            for p in s["spec"]["ports"]:
                out.add((s["spec"]["type"], target(name, p["port"])))
    return out


class OnlyTheBrowserListenerIsPublished(unittest.TestCase):
    """🔴 In every auth mode and every way the chart can expose muster, what it
    publishes beyond the cluster is the browser listener (8107) and nothing
    else: never the main port (8105), the connect port or metrics. A ledger
    per mode, compared whole: it goes red if 8105 (or any other port) is
    published, and red if the browser listener goes missing."""

    BROWSER, MAIN = 8107, 8105
    # Every feature that opens another listener on, so each could be published.
    LISTENERS = ["connectors.enabled=true", "metrics.enabled=true"]
    MODES = {
        "password": [],
        "gotrue": ["auth.mode=gotrue", "publicUrl=https://muster.example.com", "gotrue.enabled=true",
                   "clientAddress.directClients=true"],
    }
    EXPOSURES = {
        "nothing": ([], set()),
        "ingress": (["ingress.enabled=true"], {("Ingress", BROWSER)}),
        "httpRoute": (["httpRoute.enabled=true", "httpRoute.parentRefs[0].name=public"], {("HTTPRoute", BROWSER)}),
        "NodePort": (["service.type=NodePort"], {("NodePort", BROWSER)}),
        "LoadBalancer": (["service.type=LoadBalancer"], {("LoadBalancer", BROWSER)}),
        "all at once": (["ingress.enabled=true", "httpRoute.enabled=true", "httpRoute.parentRefs[0].name=public",
                         "service.type=LoadBalancer"],
                        {("Ingress", BROWSER), ("HTTPRoute", BROWSER), ("LoadBalancer", BROWSER)}),
    }

    def test_the_published_port_ledger_per_mode(self):
        n = 0
        for mode, mode_sets in self.MODES.items():
            for exposure, (sets, want) in self.EXPOSURES.items():
                for extra in ([], self.LISTENERS):
                    with self.subTest(mode=mode, exposure=exposure, listeners=bool(extra)):
                        objs = render(self, sets=mode_sets + sets + extra)
                        self.assertEqual(published_ports(objs), want)
                        # The published number IS the browser listener: the
                        # server is told to listen there.
                        self.assertEqual(server_env(objs)["MUSTER_BROWSER_PORT"]["value"], str(self.BROWSER))
                        n += 1
        self.assertEqual(n, len(self.MODES) * len(self.EXPOSURES) * 2, "instrument check: a mode was skipped")

    def test_the_machine_port_stays_inside_the_cluster(self):
        # The in-cluster Service still carries it (agents dial it), as ClusterIP.
        for mode_sets in self.MODES.values():
            objs = render(self, sets=mode_sets + ["service.type=LoadBalancer"])
            svc = [s for s in kinds(objs, "Service") if s["metadata"]["name"] == "t-muster"][0]
            self.assertEqual(svc["spec"]["type"], "ClusterIP")
            self.assertIn(self.MAIN, {p["port"] for p in svc["spec"]["ports"]})

    def test_the_ledger_can_see_a_published_machine_port(self):
        # Positive control on the instrument: a hand-built NodePort Service on
        # the main port, and an Ingress to it, are both seen.
        objs = render(self, sets=["ingress.enabled=true"])
        svc = [s for s in kinds(objs, "Service") if s["metadata"]["name"] == "t-muster"][0]
        svc["spec"]["type"] = "NodePort"
        for ing in kinds(objs, "Ingress"):
            ing["spec"]["rules"][0]["http"]["paths"][0]["backend"]["service"]["port"] = {"name": "http"}
        for ing in kinds(objs, "Ingress"):
            ing["spec"]["defaultBackend"] = {"service": {"name": "t-muster", "port": {"number": self.MAIN}}}
        got = published_ports(objs)
        self.assertIn(("NodePort", self.MAIN), got)
        self.assertIn(("Ingress", self.MAIN), got)
        self.assertIn(("Ingress default", self.MAIN), got)

    def test_the_notes_warn_an_upgrade_whose_public_service_moved(self):
        # A NodePort/LoadBalancer install's address moves to <release>-muster-browser:
        # the notes say so, and print how to read that Service's real address.
        for kind, addr in (("NodePort", "{.spec.ports[0].nodePort}"), ("LoadBalancer", "{.status.loadBalancer.ingress[0].ip}")):
            notes = install_notes(self, sets=[f"service.type={kind}"])
            self.assertIn(f"UPGRADING FROM AN EARLIER CHART: service.type={kind} now types", notes)
            self.assertIn("t-muster-browser", notes)
            self.assertIn(f"get svc t-muster-browser -o jsonpath='{addr}", notes)
            self.assertIn("a plain-http URL", notes)
        # Control: ClusterIP, nothing moved, no warning.
        self.assertNotIn("UPGRADING FROM AN EARLIER CHART", install_notes(self))

    def test_an_unknown_service_type_is_refused(self):
        refused(self, "service/type", sets=["service.type=ExternalName"])

class UsagePing(unittest.TestCase):
    """usagePing.enabled=false reaches the server as MUSTER_USAGE_PING=off; the
    default (true) sets nothing, so the server's own default (on, unless
    DO_NOT_TRACK) applies — and server.extraEnv may still add DO_NOT_TRACK."""

    def test_off_reaches_the_server(self):
        env = server_env(render(self, sets=["usagePing.enabled=false"]))
        self.assertEqual(env.get("MUSTER_USAGE_PING", {}).get("value"), "off")

    def test_default_sets_nothing(self):
        env = server_env(render(self))
        self.assertIn("MUSTER_SECURE_COOKIES", env, "instrument check: the server env rendered")
        self.assertNotIn("MUSTER_USAGE_PING", env)

    def test_do_not_track_through_extra_env(self):
        env = server_env(render(self, sets=["server.extraEnv[0].name=DO_NOT_TRACK"], strings=["server.extraEnv[0].value=1"]))
        self.assertEqual(env.get("DO_NOT_TRACK", {}).get("value"), "1")


class ReleaseBuildUsageExit(unittest.TestCase):
    """scripts/release-build.sh exits 2 (usage/setup), not 1 (a check failed),
    when deploy/.env.example is missing — as for the compose file beside it."""

    def test_missing_env_example_exits_2(self):
        with tempfile.TemporaryDirectory() as d:
            os.makedirs(os.path.join(d, "scripts"))
            os.makedirs(os.path.join(d, "deploy"))
            shutil.copy(RELEASE_BUILD, os.path.join(d, "scripts", "release-build.sh"))
            open(os.path.join(d, "deploy", "docker-compose.yml"), "w").close()
            p = subprocess.run(["bash", os.path.join(d, "scripts", "release-build.sh"), "1.2.3"],
                               capture_output=True, text=True, env=dict(os.environ, DIST=os.path.join(d, "dist")))
            self.assertIn("deploy/.env.example is missing", p.stderr)
            self.assertEqual(p.returncode, 2, p.stderr)
            # Control: with it present, the next missing piece is named instead.
            open(os.path.join(d, "deploy", ".env.example"), "w").close()
            p = subprocess.run(["bash", os.path.join(d, "scripts", "release-build.sh"), "1.2.3"],
                               capture_output=True, text=True, env=dict(os.environ, DIST=os.path.join(d, "dist")))
            self.assertNotIn(".env.example is missing", p.stderr)
            self.assertIn("charts/muster/Chart.yaml is missing", p.stderr)
            self.assertEqual(p.returncode, 2, p.stderr)



class ChiefPrimaryRollover(unittest.TestCase):
    """chief.primaryRolloverTokens reaches the server as
    MUSTER_CHIEF_PRIMARY_ROLLOVER_TOKENS, "0" (off) included; unset renders no
    variable (the server's default, on for every chief)."""

    def test_set_renders_its_value(self):
        for v in ("200000", "0"):
            env = server_env(render(self, strings=[f"chief.primaryRolloverTokens={v}"]))
            self.assertIn("MUSTER_CHIEF_PRIMARY_ROLLOVER_TOKENS", env, f"set to {v!r}")
            self.assertEqual(env["MUSTER_CHIEF_PRIMARY_ROLLOVER_TOKENS"]["value"], v)

    def test_unset_renders_nothing(self):
        env = server_env(render(self))
        self.assertNotIn("MUSTER_CHIEF_PRIMARY_ROLLOVER_TOKENS", env)
        self.assertIn("MUSTER_BROWSER_PORT", env, "instrument check: the server's env was read")

if __name__ == "__main__":
    unittest.main(verbosity=2)
