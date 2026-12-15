package store

import "time"

// SaveHolidayYear keeps a downloaded year file in cache.db (re-creatable, never synced). Year 0
// with no content only records when updates were last checked.
func (s *Store) SaveHolidayYear(year int, raw []byte, at time.Time) error {
	_, err := s.cacheDB.Exec(`INSERT INTO schedule_holidays (year, raw_json, fetched_at) VALUES (?, ?, ?)
ON CONFLICT(year) DO UPDATE SET raw_json=excluded.raw_json, fetched_at=excluded.fetched_at`, year, string(raw), at.Unix())
	return err
}

// HolidayYears returns the downloaded year files and when updates were last checked.
func (s *Store) HolidayYears() ([][]byte, time.Time, error) {
	rows, err := s.cacheDB.Query(`SELECT year, raw_json, fetched_at FROM schedule_holidays ORDER BY year`)
	if err != nil {
		return nil, time.Time{}, err
	}
	defer rows.Close()
	var out [][]byte
	var checked time.Time
	for rows.Next() {
		var year int
		var raw string
		var at int64
		if err := rows.Scan(&year, &raw, &at); err != nil {
			return nil, time.Time{}, err
		}
		if year == 0 {
			checked = time.Unix(at, 0)
		} else {
			out = append(out, []byte(raw))
		}
	}
	return out, checked, rows.Err()
}
