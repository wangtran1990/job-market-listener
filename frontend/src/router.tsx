import { BrowserRouter, Routes, Route } from "react-router";
import { Dashboard } from "./pages/Dashboard";
import { JobExplorer } from "./pages/JobExplorer";
import { CVMatch } from "./pages/CVMatch";
import { Ops } from "./pages/Ops";

/**
 * Application router. Uses the unified `react-router` package (v8), NOT
 * `react-router-dom`. BrowserRouter is provided here; pages mount under it.
 */
export function Router() {
  return (
    <BrowserRouter>
      <Routes>
        <Route path="/" element={<Dashboard />} />
        <Route path="/jobs" element={<JobExplorer />} />
        <Route path="/cv-match" element={<CVMatch />} />
        <Route path="/ops" element={<Ops />} />
      </Routes>
    </BrowserRouter>
  );
}
