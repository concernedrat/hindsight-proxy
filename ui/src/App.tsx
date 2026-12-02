import { NavLink, Route, Routes, Navigate } from "react-router-dom";
import { Button, Text, Tooltip } from "@fluentui/react-components";
import { WeatherMoonRegular, WeatherSunnyRegular } from "@fluentui/react-icons";
import Dashboard from "./pages/Dashboard";
import Turns from "./pages/Turns";
import Retains from "./pages/Retains";
import Sessions from "./pages/Sessions";
import SettingsPage from "./pages/Settings";

const links = [
  { to: "/", label: "Dashboard", end: true },
  { to: "/turns", label: "Turns" },
  { to: "/retains", label: "Retain log" },
  { to: "/sessions", label: "Sessions" },
  { to: "/settings", label: "Settings" },
];

export default function App({ dark, onToggleTheme }: { dark: boolean; onToggleTheme: () => void }) {
  return (
    <div className="layout">
      <nav className="nav">
        <div className="brand">
          <svg width="28" height="28" viewBox="0 0 64 64" aria-hidden><circle cx="32" cy="32" r="30" fill="#161d2b" /><circle cx="32" cy="32" r="12" fill="#e3923a" /><circle cx="32" cy="32" r="22" fill="none" stroke="#e3923a" strokeWidth="4" /></svg>
          <Text weight="semibold" size={400}>hindsight-proxy</Text>
        </div>
        {links.map((l) => (
          <NavLink key={l.to} to={l.to} end={l.end} style={{ textDecoration: "none" }}>
            {({ isActive }) => <Button appearance={isActive ? "primary" : "subtle"} style={{ width: "100%", justifyContent: "flex-start" }}>{l.label}</Button>}
          </NavLink>
        ))}
        <div style={{ flex: 1 }} />
        <Tooltip content={dark ? "Light theme" : "Dark theme"} relationship="label">
          <Button appearance="subtle" icon={dark ? <WeatherSunnyRegular /> : <WeatherMoonRegular />} onClick={onToggleTheme} />
        </Tooltip>
      </nav>
      <main className="main">
        <Routes>
          <Route path="/" element={<Dashboard />} />
          <Route path="/turns" element={<Turns />} />
          <Route path="/turns/:id" element={<Turns />} />
          <Route path="/retains" element={<Retains />} />
          <Route path="/sessions" element={<Sessions />} />
          <Route path="/settings" element={<SettingsPage />} />
          <Route path="*" element={<Navigate to="/" replace />} />
        </Routes>
      </main>
    </div>
  );
}
