import { useSearchParams } from "react-router";
import { useMemo, useState } from "react";
import { useJobs } from "../api/queries";
import { useFacets } from "../api/queries";
import type { JobsQueryParams, WorkMode } from "../api/types";
import { JobFilters } from "../components/JobFilters";
import { JobTable } from "../components/JobTable";
import { JobDetailDrawer } from "../components/JobDetailDrawer";

export function JobExplorer() {
  const [searchParams] = useSearchParams();
  const [drawerOpen, setDrawerOpen] = useState(false);
  const [selectedJobId, setSelectedJobId] = useState<number | null>(null);
  const [page, setPage] = useState(1);

  const facets = useFacets();

  const params = useMemo<JobsQueryParams>(() => {
    const p: JobsQueryParams = {};
    const q = searchParams.get("q");
    if (q) p.q = q;
    const city = searchParams.get("city");
    if (city) p.city = city;
    const role = searchParams.get("role");
    if (role) p.role = role;
    const level = searchParams.get("level");
    if (level) p.level = level;
    const wm = searchParams.get("work_mode");
    if (wm) p.work_mode = wm as WorkMode;
    const source = searchParams.get("source");
    if (source) p.source = source;
    const skill = searchParams.get("skill");
    if (skill) p.skill = skill;
    const ms = searchParams.get("min_salary");
    if (ms) p.min_salary = Number(ms);
    const pw = searchParams.get("posted_within");
    if (pw) p.posted_within = Number(pw);
    p.page = page;
    p.page_size = 20;
    return p;
  }, [searchParams, page]);

  const { data } = useJobs(params);

  return (
    <div className="page">
      <div className="page__header">
        <h1 className="page__title">Khám phá công việc</h1>
        <p className="page__subtitle">
          Tìm kiếm và lọc tin tuyển dụng. Nhấn vào hàng để xem chi tiết
          chuẩn hóa (không hiển thị nguyên văn JD).
        </p>
      </div>

      <JobFilters
        facets={facets.data ?? {
          cities: [],
          roles: [],
          levels: [],
          sources: [],
          work_modes: [],
          skills: [],
        }}
        onChange={() => setPage(1)}
      />

      <div className="job-explorer__table-wrap">
        <JobTable
          items={data?.items ?? []}
          total={data?.total ?? 0}
          page={page}
          pageSize={20}
          onPageChange={setPage}
          onJobClick={(id: number) => {
            setSelectedJobId(id);
            setDrawerOpen(true);
          }}
        />
      </div>

      <JobDetailDrawer
        isOpen={drawerOpen}
        jobId={selectedJobId}
        onClose={() => setDrawerOpen(false)}
      />
    </div>
  );
}
