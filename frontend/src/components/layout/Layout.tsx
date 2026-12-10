import { Outlet, useLocation } from "react-router";
import { Navbar } from "./Navbar";
import { Sidebar, type SidebarRoute } from "./Sidebar";

const ROUTES: SidebarRoute[] = [
  { path: "/", label: "Dashboard" },
  { path: "/jobs", label: "Job Explorer" },
  { path: "/cv-match", label: "CV Match" },
  { path: "/ops", label: "Ops" },
];

export function Layout() {
  const location = useLocation();

  return (
    <div className="layout">
      <Sidebar routes={ROUTES} activePath={location.pathname} />
      <div className="layout__main">
        <Navbar pathname={location.pathname} />
        <main className="layout__body">
          <Outlet />
        </main>
      </div>
    </div>
  );
}
