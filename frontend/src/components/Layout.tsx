import { Outlet, useLocation } from "react-router";
import { Sidebar } from "./Sidebar";
import { Navbar } from "./Navbar";

const routes = [
  { path: "/", label: "Dashboard" },
  { path: "/jobs", label: "Job Explorer" },
  { path: "/cv-match", label: "CV Match" },
  { path: "/ops", label: "Ops" },
];

export function Layout() {
  const location = useLocation();

  return (
    <div className="layout">
      <Sidebar routes={routes} active={location.pathname} />
      <div className="layout__main">
        <Navbar pathname={location.pathname} />
        <div className="layout__body"><Outlet /></div>
      </div>
    </div>
  );
}
