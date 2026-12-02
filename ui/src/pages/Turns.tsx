import React from "react";
import { useNavigate, useParams } from "react-router-dom";
import { Badge, Button, Card, Dropdown, Option, Spinner, Text, Title2 } from "@fluentui/react-components";
import { fmtDate, fmtTime, getJSON, short, usePoll, type Turn } from "../api";

export function IntentBadge({ intent }: { intent: string }) {
  const color = intent === "recall" ? "brand" : intent === "both" ? "important" : intent === "retain" ? "success" : "subtle";
  return <Badge appearance="tint" color={color as "brand"}>{intent}</Badge>;
}

function Detail({ id, onClose }: { id: number; onClose: () => void }) {
  const [t, setT] = React.useState<Turn>();
  const [err, setErr] = React.useState<string>();
  React.useEffect(() => {
    setT(undefined); setErr(undefined);
    getJSON<Turn>(`/turns/${id}`).then(setT).catch((e) => setErr(String(e)));
  }, [id]);
  if (err) return <Card><Text style={{ color: "crimson" }}>{err}</Text></Card>;
  if (!t) return <Card><Spinner size="tiny" /></Card>;
  return (
    <Card>
      <div className="row">
        <Text weight="semibold">Turn #{t.id}</Text>
        <IntentBadge intent={t.intent} />
        <Text className="muted">{fmtDate(t.time)} · {t.project} · session <span className="mono">{short(t.session)}</span> · message {t.msg}</Text>
        <div style={{ flex: 1 }} />
        <Button size="small" onClick={onClose}>close</Button>
      </div>
      <div className="kv">
        <Text className="muted">gate</Text><Text>{t.via} in {t.gateMs} ms · whole enrich {t.totalMs} ms</Text>
        <Text className="muted">query</Text><Text>{t.query || <span className="muted">none</span>}</Text>
        {t.remember && <><Text className="muted">remember</Text><Text>{t.remember}</Text></>}
        <Text className="muted">recall</Text><Text>{t.recalled} results · {t.kept} kept · {t.belowScore} below score · {t.injectedTokens} tokens injected{t.bootstrap ? " · with standing pages" : ""}{t.reinserted ? ` · ${t.reinserted} earlier blocks re-inserted` : ""}</Text>
        <Text className="muted">answer</Text><Text>{t.stopReason ? `${t.stopReason} · ${t.answerChars} chars` : "in progress"}{t.retained ? ` · retain ${t.retained}` : ""}</Text>
      </div>
      <div className="detail">
        <div className="col">
          <Text weight="semibold" size={200}>Prompt</Text>
          <pre className="block">{t.prompt}</pre>
        </div>
        <div className="col">
          <Text weight="semibold" size={200}>Injected block {t.block ? "" : "(nothing injected)"}</Text>
          {t.block && <pre className="block">{t.block}</pre>}
        </div>
      </div>
    </Card>
  );
}

export default function Turns() {
  const { id } = useParams();
  const nav = useNavigate();
  const [project, setProject] = React.useState("");
  const { data, error, loading } = usePoll<Turn[]>(`/turns?limit=200${project ? `&project=${encodeURIComponent(project)}` : ""}`);
  const sel = id ? Number(id) : undefined;
  const projects = React.useMemo(() => Array.from(new Set((data ?? []).map((t) => t.project))).sort(), [data]);
  if (loading && !data) return <Spinner label="Loading" />;
  if (error && !data) return <Text style={{ color: "crimson" }}>{error}</Text>;
  const rows = data ?? [];
  return (
    <div className="col">
      <div className="row">
        <Title2>Turns</Title2>
        <Dropdown placeholder="all projects" value={project} selectedOptions={[project]} onOptionSelect={(_, d) => setProject(d.optionValue ?? "")} style={{ minWidth: 160 }}>
          <Option value="">all projects</Option>
          {projects.map((p) => <Option key={p} value={p}>{p}</Option>)}
        </Dropdown>
        <Text className="muted">{rows.length} shown · click a row for the injected block</Text>
      </div>
      {sel !== undefined && <Detail id={sel} onClose={() => nav("/turns")} />}
      <Card>
        {rows.length === 0 ? <Text className="muted">No turns recorded yet.</Text> : (
          <table className="tbl">
            <thead><tr><th>time</th><th>project</th><th>session</th><th>intent</th><th>via</th><th>query</th><th className="num">recalled</th><th className="num">kept</th><th className="num">tokens</th><th className="num">gate ms</th><th>stop</th><th>retain</th></tr></thead>
            <tbody>
              {rows.map((t) => (
                <tr key={t.id} className={"click" + (t.id === sel ? " sel" : "")} onClick={() => nav(`/turns/${t.id}`)}>
                  <td>{fmtTime(t.time)}</td>
                  <td>{t.project}</td>
                  <td className="mono">{short(t.session)}</td>
                  <td><IntentBadge intent={t.intent} /></td>
                  <td className="muted">{t.via}</td>
                  <td>{t.query || <span className="muted">{t.prompt}</span>}</td>
                  <td className="num">{t.recalled}</td>
                  <td className="num">{t.kept}</td>
                  <td className="num">{t.injectedTokens}{t.bootstrap ? "*" : ""}</td>
                  <td className="num">{t.gateMs}</td>
                  <td className="muted">{t.stopReason ?? "…"}</td>
                  <td className="muted">{t.retained ?? ""}</td>
                </tr>
              ))}
            </tbody>
          </table>
        )}
        <Text size={200} className="muted">* includes the standing pages injected on a session's first prompt.</Text>
      </Card>
    </div>
  );
}
