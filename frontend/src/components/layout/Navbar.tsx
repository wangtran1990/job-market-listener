import { Link } from "react-router";

interface NavbarProps {
  pathname: string;
}

const ROUTE_TITLES: Record<string, string> = {
  "/": "Tổng quan thị trường",
  "/jobs": "Khám phá công việc",
  "/cv-match": "Đối chiếu CV",
  "/ops": "Hệ thống vận hành",
};

export function Navbar({ pathname }: NavbarProps) {
  return (
    <header className="navbar">
      <div className="navbar__inner">
        <span className="navbar__title">{ROUTE_TITLES[pathname] ?? "JML"}</span>
        <div className="navbar__actions">
          <Link to="/" className="navbar__link">
            Trang chủ
          </Link>
        </div>
      </div>
    </header>
  );
}
