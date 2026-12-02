import { Link } from "react-router-dom";
import { Card, Spinner, Text, Title2 } from "@fluentui/react-components";
import { ago, fmtDate, usePoll, type Session } from "../api";

export default function Sessions() {
  const { data, error, loading } = usePoll<Session[]>("/sessions");
  if (loading && !data) return <Spinner label="Loading" />;
  if (error && !data) return <Text style={{ color: "crimson" }}>{error}</Text>;
  const rows = data ?? [];
  return (
    <div className="col">
      <div className="row"><Title2>Sessions</Title2><Text className="muted">Claude Code sessions recorded by the proxy</Text></div>
      <Card>
        {rows.length === 0 ? <Text className="muted">No sessions yet.</Text> : (
          <table className="tbl">
            <thead><tr><th>session</th><th>project</th><th>started</th><th>last turn</th><th className="num">turns</th><th className="num">with recall</th><th className="num">injected tokens</th><th className="num">retained</th></tr></thead>
            <tbody>
              {rows.map((s) => (
                <tr key={s.id}>
                  <td className="mono">{s.id}</td>
                  <td><Link to={`/turns`}>{s.project}</Link></td>
                  <td>{fmtDate(s.first)}</td>
                  <td>{ago(s.last)} ago</td>
                  <td className="num">{s.turns}</td>
                  <td className="num">{s.recalls}</td>
                  <td className="num">{s.injectedTokens.toLocaleString()}</td>
                  <td className="num">{s.retained}</td>
                </tr>
              ))}
            </tbody>
          </table>
        )}
      </Card>
    </div>
  );
}
