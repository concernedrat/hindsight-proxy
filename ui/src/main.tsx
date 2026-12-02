import React from "react";
import ReactDOM from "react-dom/client";
import { BrowserRouter } from "react-router-dom";
import { FluentProvider } from "@fluentui/react-components";
import { darkTheme, lightTheme } from "./theme";
import App from "./App";
import "./styles.css";

class ErrorBoundary extends React.Component<{ children: React.ReactNode }, { error?: Error }> {
  state = { error: undefined as Error | undefined };
  static getDerivedStateFromError(error: Error) { return { error }; }
  render() {
    if (this.state.error) {
      return <div style={{ padding: 24, fontFamily: "sans-serif" }}><h2>Something broke in the UI</h2><pre>{String(this.state.error)}</pre><a href="/_/">reload</a></div>;
    }
    return this.props.children;
  }
}

function readTheme(): boolean {
  try {
    const saved = localStorage.getItem("hindsight-proxy.theme");
    if (saved === "dark" || saved === "light") return saved === "dark";
  } catch { /* ignore */ }
  return window.matchMedia("(prefers-color-scheme: dark)").matches;
}

function Root() {
  const [dark, setDark] = React.useState(readTheme);
  React.useEffect(() => {
    document.documentElement.dataset.theme = dark ? "dark" : "light";
    document.documentElement.style.colorScheme = dark ? "dark" : "light";
    document.body.style.background = dark ? "#12161f" : "#f6f4ef";
  }, [dark]);
  const toggle = () => setDark((d) => { try { localStorage.setItem("hindsight-proxy.theme", d ? "light" : "dark"); } catch { /* ignore */ } return !d; });
  return (
    <FluentProvider theme={dark ? darkTheme : lightTheme} style={{ minHeight: "100vh" }}>
      <ErrorBoundary>
        <BrowserRouter basename="/_">
          <App dark={dark} onToggleTheme={toggle} />
        </BrowserRouter>
      </ErrorBoundary>
    </FluentProvider>
  );
}

ReactDOM.createRoot(document.getElementById("root")!).render(
  <React.StrictMode>
    <Root />
  </React.StrictMode>,
);
