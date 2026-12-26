import { BrowserRouter, Navigate, Route, Routes } from "react-router";
import { useFeatures } from "../api/queries";
import { Layout } from "../components/layout/Layout";
import { CVMatchPage } from "../features/cv-match/CVMatchPage";
import { DashboardPage } from "../features/dashboard/DashboardPage";
import { JobExplorerPage } from "../features/jobs/JobExplorerPage";
import { OpsPage } from "../features/ops/OpsPage";

function CVMatchRoute() {
  const { cvMatch, isLoading } = useFeatures();
  if (isLoading) return null;
  if (!cvMatch) return <Navigate to="/" replace />;
  return <CVMatchPage />;
}

/**
 * Application router using unified `react-router` v8.
 * All primary pages mount inside `<Layout />` so Sidebar and Navbar render consistently.
 */
export function Router() {
  return (
    <BrowserRouter>
      <Routes>
        <Route element={<Layout />}>
          <Route path="/" element={<DashboardPage />} />
          <Route path="/jobs" element={<JobExplorerPage />} />
          <Route path="/cv-match" element={<CVMatchRoute />} />
          <Route path="/ops" element={<OpsPage />} />
          <Route path="*" element={<Navigate to="/" replace />} />
        </Route>
      </Routes>
    </BrowserRouter>
  );
}
