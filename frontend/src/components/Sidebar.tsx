import { Link, useLocation } from "react-router";
import { useState } from "react";

interface SidebarProps {
  routes: Array<{ path: string; label: string }>;
  active: string;
}

export function Sidebar({ routes }: SidebarProps) {
  const [open, setOpen] = useState(false);
  const location = useLocation();

  return (
    <>
      <aside className={`sidebar ${open ? "sidebar--open" : ""}`}>
        <div className="sidebar__brand">
          <Link to="/" className="brand" aria-label="Vietnam IT Job Market Listener">
            JML
          </Link>
          <button
            className="sidebar__close"
            onClick={() => setOpen(false)}
            aria-hidden="true"
          >
            ✕
          </button>
        </div>
        <nav className="sidebar__nav" aria-label="Main navigation">
          {routes.map((r) => {
            const isActive = location.pathname === r.path;
            return (
              <Link
                key={r.path}
                to={r.path}
                className={`nav-item ${isActive ? "nav-item--active" : ""}`}
                aria-current={isActive ? "page" : undefined}
              >
                <span className="nav-item__label">{r.label}</span>
              </Link>
            );
          })}
        </nav>
        <button
          className="sidebar__overlay"
          onClick={() => setOpen(false)}
          aria-hidden="true"
        />
      </aside>
      <button
        className="sidebar__toggle"
        onClick={() => setOpen((o) => !o)}
        aria-label={open ? "Đóng menu" : "Mở menu"}
        aria-expanded={open}
      >
        ☰
      </button>
    </>
  );
}
