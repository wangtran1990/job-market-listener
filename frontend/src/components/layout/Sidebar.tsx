import { useEffect, useState } from "react";
import { Link } from "react-router";

export interface SidebarRoute {
  path: string;
  label: string;
}

interface SidebarProps {
  routes: SidebarRoute[];
  activePath: string;
}

export function Sidebar({ routes, activePath }: SidebarProps) {
  const [open, setOpen] = useState(false);

  useEffect(() => {
    if (!open) return;
    const handleKeyDown = (e: KeyboardEvent) => {
      if (e.key === "Escape") {
        setOpen(false);
      }
    };
    window.addEventListener("keydown", handleKeyDown);
    return () => window.removeEventListener("keydown", handleKeyDown);
  }, [open]);

  return (
    <>
      <aside className={`sidebar ${open ? "sidebar--open" : ""}`}>
        <div className="sidebar__brand">
          <Link
            to="/"
            className="brand"
            aria-label="Vietnam IT Job Market Listener"
            onClick={() => setOpen(false)}
          >
            JML
          </Link>
          <button
            type="button"
            className="sidebar__close"
            onClick={() => setOpen(false)}
            aria-label="Đóng thanh điều hướng"
          >
            ✕
          </button>
        </div>
        <nav className="sidebar__nav" aria-label="Điều hướng chính">
          {routes.map((r) => {
            const isActive = activePath === r.path;
            return (
              <Link
                key={r.path}
                to={r.path}
                className={`nav-item ${isActive ? "nav-item--active" : ""}`}
                aria-current={isActive ? "page" : undefined}
                onClick={() => setOpen(false)}
              >
                <span className="nav-item__label">{r.label}</span>
              </Link>
            );
          })}
        </nav>
      </aside>
      <div
        className={`sidebar__overlay ${open ? "sidebar__overlay--open" : ""}`}
        onClick={() => setOpen(false)}
        aria-hidden="true"
      />
      <button
        type="button"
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
