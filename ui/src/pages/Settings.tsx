import React from "react";
import { Button, Card, Field, Input, Spinner, Switch, Text, Title2 } from "@fluentui/react-components";
import { getJSON, putJSON, usePoll, type Overview, type Settings } from "../api";

export default function SettingsPage() {
  const { data: ov } = usePoll<Overview>("/overview", 10000);
  const [form, setForm] = React.useState<Settings>();
  const [saving, setSaving] = React.useState(false);
  const [msg, setMsg] = React.useState<string>();
  React.useEffect(() => { getJSON<Settings>("/settings").then(setForm).catch((e) => setMsg(String(e))); }, []);
  if (!form) return <Spinner label="Loading" />;
  const set = <K extends keyof Settings>(k: K, v: Settings[K]) => setForm({ ...form, [k]: v });
  const save = () => {
    setSaving(true); setMsg(undefined);
    putJSON<Settings>("/settings", form)
      .then((s) => { setForm(s); setMsg("saved"); })
      .catch((e) => setMsg(String(e)))
      .finally(() => setSaving(false));
  };
  return (
    <div className="col">
      <Title2>Settings</Title2>
      <Card>
        <Text weight="semibold">Runtime</Text>
        <Text size={200} className="muted">These take effect at once and are saved in the proxy database, where they win over <span className="mono">{ov?.config.path ?? "~/.config/hindsight-proxy/config.toml"}</span> on later starts.</Text>
        <div className="settings-grid">
          <Switch label="Recall memories into prompts" checked={form.recallEnabled} onChange={(_, d) => set("recallEnabled", d.checked)} />
          <Switch label="Standing pages on a session's first prompt" checked={form.bootstrap} onChange={(_, d) => set("bootstrap", d.checked)} />
          <Switch label="Retain finished turns" checked={form.retainEnabled} onChange={(_, d) => set("retainEnabled", d.checked)} />
        </div>
        <div className="settings-grid">
          <Field label="Minimum score" hint="drop recall results whose final score is below this; relevant ones score ≳0.7, noise ≲0.2">
            <Input type="number" step={0.05} min={0} max={2} value={String(form.minScore)} onChange={(_, d) => set("minScore", Number(d.value))} />
          </Field>
          <Field label="Recall cap (tokens)" hint="per prompt">
            <Input type="number" step={100} min={100} max={20000} value={String(form.maxTokens)} onChange={(_, d) => set("maxTokens", Number(d.value))} />
          </Field>
          <Field label="Standing pages cap (tokens)" hint="first prompt of a session">
            <Input type="number" step={100} min={0} max={20000} value={String(form.bootstrapMaxTokens)} onChange={(_, d) => set("bootstrapMaxTokens", Number(d.value))} />
          </Field>
        </div>
        <div className="row">
          <Button appearance="primary" disabled={saving} onClick={save}>Save</Button>
          {saving && <Spinner size="tiny" />}
          {msg && <Text size={200} className="muted">{msg}</Text>}
        </div>
      </Card>
      {ov && (
        <Card>
          <Text weight="semibold">From config.toml (restart to change)</Text>
          <div className="kv">
            <Text className="muted">listen</Text><Text className="mono">{ov.listen}</Text>
            <Text className="muted">upstream</Text><Text className="mono">{ov.upstream}</Text>
            <Text className="muted">hindsight</Text><Text className="mono">{ov.hindsight.url} · bank {ov.hindsight.bank}</Text>
            <Text className="muted">gate model</Text><Text className="mono">{ov.gate.model} · {ov.gate.timeoutSeconds}s timeout · key {ov.config.keyFile}</Text>
            <Text className="muted">retain</Text><Text className="mono">{JSON.stringify(ov.config.retain)}</Text>
          </div>
        </Card>
      )}
    </div>
  );
}
