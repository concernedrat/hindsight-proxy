import { Link } from "react-router-dom";
import { Badge, Card, Spinner, Text, Title2 } from "@fluentui/react-components";
import { ago, fmtTime, short, usePoll, type Overview } from "../api";
import { IntentBadge } from "./Turns";

function Tile({ label, value, hint }: { label: string; value: number | string; hint?: string }) {
  return (
    <div className="tile">
      <Text size={200} className="muted">{label}</Text>
      <div className="n">{value}</div>
      {hint && <Text size={200} className="muted">{hint}</Text>}
    </div>
  );
}

export default function Dashboard() {
  const { data, error, loading } = usePoll<Overview>("/overview");
  if (loading && !data) return <Spinner label="Loading" />;
  if (error && !data) return <Text style={{ color: "crimson" }}>{error}</Text>;
  if (!data) return null;
  const c = data.counters;
  const hs = data.hindsight;
  const st = (hs.stats ?? {}) as Record<string, number | string>;
  const now = new Date(data.now).getTime();
  const healthy = hs.ok && data.gate.llm;
  return (
    <div className="col">
      {error && <Text size={200} style={{ color: "crimson" }}>Update failed: {error}. Showing the last loaded state.</Text>}
      <div className="row">
        <Title2>Dashboard</Title2>
        <Badge color={healthy ? "success" : "warning"} appearance="filled">{healthy ? "healthy" : "degraded"}</Badge>
        <Text className="muted">up {ago(data.started, now)} · {data.version}</Text>
      </div>

      <div className="tiles">
        <Tile label="Human turns" value={c.mainTurns} hint={`${c.toolLoop} tool-loop · ${c.passthrough} side calls`} />
        <Tile label="Recalls" value={c.recalls} hint={c.recallErrors ? `${c.recallErrors} failed` : "no failures"} />
        <Tile label="Injected tokens" value={c.injectedTokens.toLocaleString()} hint={c.mainTurns ? `${Math.round(c.injectedTokens / c.mainTurns)} / turn` : undefined} />
        <Tile label="Gate" value={`${c.gateLlm} llm`} hint={`${c.gateRegex} regex · ${c.gateFallback} fallback`} />
        <Tile label="Retained" value={c.retainOk} hint={`${c.retainFailed} failed · ${c.retainSkipped} skipped · ${c.retainDropped} dropped`} />
        <Tile label="Queue" value={`${data.queue.depth} / ${data.queue.cap}`} />
      </div>

      <div className="grid">
        <Card>
          <div className="row"><Text weight="semibold">Hindsight</Text><Badge color={hs.ok ? "success" : "danger"}>{hs.ok ? "reachable" : "down"}</Badge></div>
          <div className="kv">
            <Text className="muted">url</Text><Text className="mono">{hs.url}</Text>
            <Text className="muted">bank</Text><Text className="mono">{hs.bank}</Text>
            {hs.err && <><Text className="muted">error</Text><Text style={{ color: "crimson" }}>{hs.err}</Text></>}
            {hs.ok && <>
              <Text className="muted">memories</Text><Text>{Number(st.total_nodes ?? 0).toLocaleString()} ({Number(st.total_observations ?? 0).toLocaleString()} observations)</Text>
              <Text className="muted">pending ops</Text><Text>{String(st.pending_operations ?? 0)} pending · {String(st.failed_operations ?? 0)} failed</Text>
              <Text className="muted">last write</Text><Text>{st.last_memory_write_at ? ago(String(st.last_memory_write_at), now) + " ago" : "never"}</Text>
              <Text className="muted">last consolidation</Text><Text>{st.last_consolidated_at ? ago(String(st.last_consolidated_at), now) + " ago" : "never"}</Text>
            </>}
          </div>
        </Card>
        <Card>
          <div className="row"><Text weight="semibold">Gate</Text><Badge color={data.gate.llm ? "success" : "warning"}>{data.gate.llm ? "llm" : "heuristics only"}</Badge></div>
          <div className="kv">
            <Text className="muted">model</Text><Text className="mono">{data.gate.model}</Text>
            <Text className="muted">timeout</Text><Text>{data.gate.timeoutSeconds}s</Text>
            <Text className="muted">key file</Text><Text className="mono">{data.config.keyFile}</Text>
            <Text className="muted">upstream</Text><Text className="mono">{data.upstream}</Text>
            <Text className="muted">listen</Text><Text className="mono">{data.listen}</Text>
          </div>
        </Card>
        <Card>
          <div className="row"><Text weight="semibold">Settings</Text><Link to="/settings">edit</Link></div>
          <div className="kv">
            <Text className="muted">recall</Text><Text>{data.settings.recallEnabled ? "on" : "off"} · min score {data.settings.minScore} · cap {data.settings.maxTokens} tokens</Text>
            <Text className="muted">bootstrap</Text><Text>{data.settings.bootstrap ? `on · cap ${data.settings.bootstrapMaxTokens} tokens` : "off"}</Text>
            <Text className="muted">retain</Text><Text>{data.settings.retainEnabled ? "on" : "off"}</Text>
          </div>
        </Card>
      </div>

      <Card>
        <div className="row"><Text weight="semibold">Recent turns</Text><Link to="/turns">all</Link></div>
        {data.recent.length === 0 ? <Text className="muted">No human turns yet. Start a Claude Code session with ANTHROPIC_BASE_URL pointing here.</Text> : (
          <table className="tbl">
            <thead><tr><th>time</th><th>project</th><th>session</th><th>intent</th><th>query</th><th className="num">kept</th><th className="num">tokens</th><th className="num">ms</th></tr></thead>
            <tbody>
              {data.recent.map((t) => (
                <tr key={t.id}>
                  <td>{fmtTime(t.time)}</td>
                  <td>{t.project}</td>
                  <td className="mono">{short(t.session)}</td>
                  <td><IntentBadge intent={t.intent} /></td>
                  <td><Link to={`/turns/${t.id}`}>{t.query || <span className="muted">{t.prompt}</span>}</Link></td>
                  <td className="num">{t.kept}/{t.recalled}</td>
                  <td className="num">{t.injectedTokens}</td>
                  <td className="num">{t.totalMs}</td>
                </tr>
              ))}
            </tbody>
          </table>
        )}
      </Card>
    </div>
  );
}
