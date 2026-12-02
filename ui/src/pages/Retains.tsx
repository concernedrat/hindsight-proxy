import React from "react";
import { Badge, Card, Spinner, Text, Title2 } from "@fluentui/react-components";
import { fmtTime, short, usePoll, type Retain } from "../api";

export default function Retains() {
  const { data, error, loading } = usePoll<Retain[]>("/retains?limit=200");
  const [open, setOpen] = React.useState<number>();
  if (loading && !data) return <Spinner label="Loading" />;
  if (error && !data) return <Text style={{ color: "crimson" }}>{error}</Text>;
  const rows = data ?? [];
  return (
    <div className="col">
      <div className="row"><Title2>Retain log</Title2><Text className="muted">what was sent to Hindsight; its own extraction decides which facts survive</Text></div>
      <Card>
        {rows.length === 0 ? <Text className="muted">Nothing retained yet.</Text> : (
          <table className="tbl">
            <thead><tr><th>time</th><th>kind</th><th>project</th><th>session</th><th className="num">turn</th><th className="num">chars</th><th>result</th></tr></thead>
            <tbody>
              {rows.map((r) => (
                <React.Fragment key={r.id}>
                  <tr className={"click" + (open === r.id ? " sel" : "")} onClick={() => setOpen(open === r.id ? undefined : r.id)}>
                    <td>{fmtTime(r.time)}</td>
                    <td><Badge appearance="tint" color={r.kind === "fact" ? "success" : "informative"}>{r.kind}</Badge></td>
                    <td>{r.project}</td>
                    <td className="mono">{short(r.session)}</td>
                    <td className="num">{r.kind === "turn" ? r.turn : ""}</td>
                    <td className="num">{r.chars}</td>
                    <td>{r.ok ? <Badge color="success">sent</Badge> : <Badge color="danger">{r.err}</Badge>}</td>
                  </tr>
                  {open === r.id && <tr><td colSpan={7}><pre className="block">{r.text}</pre></td></tr>}
                </React.Fragment>
              ))}
            </tbody>
          </table>
        )}
      </Card>
    </div>
  );
}
