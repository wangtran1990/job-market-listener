import { useCallback, useMemo, useState } from "react";
import { useSearchParams } from "react-router";
import { useFacets, useJobs } from "../../api/queries";
import type { FacetsResponse, JobsQueryParams, WorkMode } from "../../api/types";
import { JobDetailDrawer } from "./JobDetailDrawer";
import { JobFilters } from "./JobFilters";
import { JobTable } from "./JobTable";

const EMPTY_FACETS: FacetsResponse = {
  cities: [],
  roles: [],
  levels: [],
  sources: [],
  work_modes: [],
  skills: [],
};

const PAGE_SIZE = 20;

export function JobExplorerPage() {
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
    if (ms) {
      const parsedSalary = Number(ms);
      if (Number.isFinite(parsedSalary) && parsedSalary > 0) {
        p.min_salary = parsedSalary;
      }
    }
    const pw = searchParams.get("posted_within");
    if (pw) {
      const parsedDays = Number(pw);
      if (Number.isFinite(parsedDays) && parsedDays > 0) {
        p.posted_within = parsedDays;
      }
    }
    p.page = page;
    p.page_size = PAGE_SIZE;
    return p;
  }, [searchParams, page]);

  const jobsQuery = useJobs(params);

  const handleFiltersChange = useCallback(() => {
    setPage(1);
  }, []);

  const handleJobClick = useCallback((id: number) => {
    setSelectedJobId(id);
    setDrawerOpen(true);
  }, []);

  const handleDrawerClose = useCallback(() => {
    setDrawerOpen(false);
  }, []);

  return (
    <div className="page">
      <div className="page__header">
        <div>
          <h1 className="page__title">Khám phá công việc</h1>
          <p className="page__subtitle">
            Tìm kiếm và lọc tin tuyển dụng. Nhấn vào hàng để xem chi tiết chuẩn hóa
            (không hiển thị nguyên văn JD).
          </p>
        </div>
      </div>

      <JobFilters
        facets={facets.data ?? EMPTY_FACETS}
        onChange={handleFiltersChange}
      />

      {jobsQuery.isError && (
        <div className="error-banner" role="alert">
          <span>
            Không thể tải danh sách công việc: {jobsQuery.error.message}
          </span>
          <button
            type="button"
            className="error-banner__retry"
            onClick={() => void jobsQuery.refetch()}
          >
            Thử lại
          </button>
        </div>
      )}

      <div className="job-explorer__table-wrap">
        <JobTable
          items={jobsQuery.data?.items ?? []}
          total={jobsQuery.data?.total ?? 0}
          page={page}
          pageSize={PAGE_SIZE}
          isLoading={jobsQuery.isLoading}
          onPageChange={setPage}
          onJobClick={handleJobClick}
        />
      </div>

      <JobDetailDrawer
        isOpen={drawerOpen}
        jobId={selectedJobId}
        onClose={handleDrawerClose}
      />
    </div>
  );
}
