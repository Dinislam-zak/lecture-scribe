package store

import (
	"context"
	"database/sql"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/ydb-platform/ydb-go-sdk/v3"
	"github.com/ydb-platform/ydb-go-sdk/v3/table"
	"github.com/ydb-platform/ydb-go-sdk/v3/table/options"
	"github.com/ydb-platform/ydb-go-sdk/v3/table/types"
	yc "github.com/ydb-platform/ydb-go-yc"

	"vvot16/lecture-notes/internal/config"
)

type Job struct {
	ID        string
	CreatedAt time.Time
	Title     string
	SourceURL string
	Status    string
	Stage     string
	Error     string
	PDFKey    string
	STTOps    string
}

type Repo struct {
	native   *ydb.Driver
	db       *sql.DB
	database string
}

func New(ctx context.Context, c config.Config) (*Repo, error) {
	dsn := c.YDBEndpoint + "/?database=" + c.YDBDatabase
	native, err := ydb.Open(ctx, dsn, yc.WithInternalCA(), yc.WithMetadataCredentials())
	if err != nil {
		return nil, err
	}
	connector, err := ydb.Connector(native)
	if err != nil {
		return nil, err
	}
	return &Repo{native: native, db: sql.OpenDB(connector), database: c.YDBDatabase}, nil
}

func (r *Repo) EnsureTable(ctx context.Context) error {
	return r.native.Table().Do(ctx, func(ctx context.Context, s table.Session) error {
		path := r.database + "/jobs"
		if _, err := s.DescribeTable(ctx, path); err == nil {
			return nil
		}
		err := s.CreateTable(ctx, path,
			options.WithColumn("job_id", types.Optional(types.TypeUTF8)),
			options.WithColumn("created_at", types.Optional(types.TypeTimestamp)),
			options.WithColumn("title", types.Optional(types.TypeUTF8)),
			options.WithColumn("source_url", types.Optional(types.TypeUTF8)),
			options.WithColumn("status", types.Optional(types.TypeUTF8)),
			options.WithColumn("stage", types.Optional(types.TypeUTF8)),
			options.WithColumn("error", types.Optional(types.TypeUTF8)),
			options.WithColumn("pdf_key", types.Optional(types.TypeUTF8)),
			options.WithColumn("stt_ops", types.Optional(types.TypeUTF8)),
			options.WithPrimaryKeyColumn("job_id"),
		)
		if err != nil && strings.Contains(err.Error(), "already exists") {
			return nil
		}
		return err
	})
}

const insertJob = `
DECLARE $job_id AS Utf8;
DECLARE $created_at AS Timestamp;
DECLARE $title AS Utf8;
DECLARE $source_url AS Utf8;
UPSERT INTO jobs (job_id, created_at, title, source_url, status, stage)
VALUES ($job_id, $created_at, $title, $source_url, "queued", "new");`

func (r *Repo) CreateJob(ctx context.Context, title, sourceURL string) (string, error) {
	id := uuid.NewString()
	_, err := r.db.ExecContext(ctx, insertJob,
		sql.Named("job_id", id),
		sql.Named("created_at", time.Now().UTC()),
		sql.Named("title", title),
		sql.Named("source_url", sourceURL),
	)
	return id, err
}

const selectCols = `SELECT job_id, created_at, title, source_url, status, stage, error, pdf_key, stt_ops FROM jobs`

func scanJob(row interface{ Scan(...any) error }) (Job, error) {
	var j Job
	var errStr, pdfKey, sttOps sql.NullString
	err := row.Scan(&j.ID, &j.CreatedAt, &j.Title, &j.SourceURL, &j.Status, &j.Stage, &errStr, &pdfKey, &sttOps)
	j.Error, j.PDFKey, j.STTOps = errStr.String, pdfKey.String, sttOps.String
	return j, err
}

func (r *Repo) GetJob(ctx context.Context, id string) (*Job, error) {
	row := r.db.QueryRowContext(ctx, selectCols+` WHERE job_id = $job_id;`, sql.Named("job_id", id))
	j, err := scanJob(row)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &j, nil
}

func (r *Repo) ListJobs(ctx context.Context) ([]Job, error) {
	rows, err := r.db.QueryContext(ctx, selectCols+` ORDER BY created_at DESC;`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var jobs []Job
	for rows.Next() {
		j, err := scanJob(rows)
		if err != nil {
			return nil, err
		}
		jobs = append(jobs, j)
	}
	return jobs, rows.Err()
}

func (r *Repo) SetProcessing(ctx context.Context, id string) error {
	_, err := r.db.ExecContext(ctx,
		`DECLARE $job_id AS Utf8; UPDATE jobs SET status = "processing" WHERE job_id = $job_id AND status = "queued";`,
		sql.Named("job_id", id))
	return err
}

func (r *Repo) SetStage(ctx context.Context, id, stage, sttOps string) error {
	if sttOps == "" {
		_, err := r.db.ExecContext(ctx,
			`DECLARE $job_id AS Utf8; DECLARE $stage AS Utf8; UPDATE jobs SET stage = $stage WHERE job_id = $job_id;`,
			sql.Named("job_id", id), sql.Named("stage", stage))
		return err
	}
	_, err := r.db.ExecContext(ctx,
		`DECLARE $job_id AS Utf8; DECLARE $stage AS Utf8; DECLARE $stt_ops AS Utf8;
		 UPDATE jobs SET stage = $stage, stt_ops = $stt_ops WHERE job_id = $job_id;`,
		sql.Named("job_id", id), sql.Named("stage", stage), sql.Named("stt_ops", sttOps))
	return err
}

func (r *Repo) SetDone(ctx context.Context, id, pdfKey string) error {
	_, err := r.db.ExecContext(ctx,
		`DECLARE $job_id AS Utf8; DECLARE $pdf_key AS Utf8;
		 UPDATE jobs SET status = "done", stage = "done", pdf_key = $pdf_key WHERE job_id = $job_id;`,
		sql.Named("job_id", id), sql.Named("pdf_key", pdfKey))
	return err
}

func (r *Repo) SetError(ctx context.Context, id, message string) error {
	_, err := r.db.ExecContext(ctx,
		`DECLARE $job_id AS Utf8; DECLARE $error AS Utf8;
		 UPDATE jobs SET status = "error", error = $error WHERE job_id = $job_id;`,
		sql.Named("job_id", id), sql.Named("error", message))
	return err
}