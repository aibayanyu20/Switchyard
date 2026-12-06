package store

// 设备专用的规则方案 (v0.32): a device can take a private copy of the shared
// 规则方案 it uses and change it without touching anybody else. A copy is an
// ordinary rule_profiles row with owner_device_id set (migration 29). Group
// ids belong to one profile, so a word-for-word copy keeps every
// group:<id> target working; only the profile id and the rule ids change,
// and nothing that routes refers to those.
//
// The store keeps copies consistent: a copy is never attached to another
// device or a subscriber (checkProfileRef, checkSubscriberProfile), a
// device that stops using its copy or is deleted takes it along
// (updateDevice, deleteDevice), and deleting the source only clears
// copied_from_id (DeleteRuleProfile).

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"unicode/utf8"

	"switchyard/internal/model"
)

// ProfileCopyError (v0.32) is the ErrConflict of a device-private profile
// operation, with the code the API answers with: no_rule_profile,
// already_private, not_private or source_deleted.
type ProfileCopyError struct {
	Code string
	Msg  string
}

func (e *ProfileCopyError) Error() string { return ErrConflict.Error() + ": " + e.Msg }
func (e *ProfileCopyError) Unwrap() error { return ErrConflict }

func copyErr(code, format string, a ...any) error {
	return &ProfileCopyError{Code: code, Msg: fmt.Sprintf(format, a...)}
}

// maxProfileNameRunes is the longest profile name (the API's limit too).
const maxProfileNameRunes = 64

// privateNameSep joins the source and device names of a private copy.
const privateNameSep = " · "

// cutRunes shortens s to at most n runes, ending in 「…」 when cut.
func cutRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	if n <= 1 {
		return string([]rune(s)[:max(n, 0)])
	}
	return string([]rune(s)[:n-1]) + "…"
}

// privateNameAt is candidate n (1 = no suffix) of privateProfileName.
func privateNameAt(source, device string, n int) string {
	suffix := ""
	if n > 1 {
		suffix = fmt.Sprintf(" (%d)", n)
	}
	avail := maxProfileNameRunes - utf8.RuneCountInString(privateNameSep) - utf8.RuneCountInString(suffix)
	ls, ld := utf8.RuneCountInString(source), utf8.RuneCountInString(device)
	if ls+ld > avail {
		// the source part is cut first (keeping a few runes of it), then
		// the device part
		keep := max(avail-ld, min(ls, 8))
		source = cutRunes(source, keep)
		device = cutRunes(device, avail-utf8.RuneCountInString(source))
	}
	return source + privateNameSep + device + suffix
}

// privateProfileName is 「<source> · <device>」, at most 64 runes (the
// source part is cut first, then the device part), with 「 (2)」「 (3)」… on a
// clash.
func privateProfileName(source, device string, taken func(string) (bool, error)) (string, error) {
	for n := 1; n <= 1000; n++ {
		name := privateNameAt(source, device, n)
		t, err := taken(name)
		if err != nil {
			return "", err
		}
		if !t {
			return name, nil
		}
	}
	return "", fmt.Errorf("%w: 找不到一个没被占用的规则方案名称", ErrConflict)
}

// autoPrivateName reports whether name is one privateProfileName makes for
// source and device (with or without a clash suffix).
func autoPrivateName(name, source, device string) bool {
	if source == "" {
		return false
	}
	for n := 1; n <= 1000; n++ {
		if privateNameAt(source, device, n) == name {
			return true
		}
	}
	return false
}

// profileNameTaken reports whether a profile other than except is named name.
func profileNameTaken(ctx context.Context, tx *sql.Tx, except int64) func(string) (bool, error) {
	return func(name string) (bool, error) {
		var one int
		err := tx.QueryRowContext(ctx, `SELECT 1 FROM rule_profiles WHERE name=? AND id<>?`, name, except).Scan(&one)
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		return err == nil, err
	}
}

// CopyRuleProfileForDevice (v0.32) copies the shared 规则方案 device
// deviceID uses into a new profile owned by it (everything: rules with
// order / enabled / notes, groups with their ids, final, inherit / exclude
// global, 防 DNS 泄露) and switches the device to it, in one transaction.
// Errors: ErrNotFound (device); ProfileCopyError no_rule_profile /
// already_private.
func (s *Store) CopyRuleProfileForDevice(ctx context.Context, deviceID int64) (model.RuleProfile, error) {
	var out model.RuleProfile
	err := s.write(ctx, func(tx *sql.Tx) error {
		var devName string
		var pid sql.NullInt64
		err := tx.QueryRowContext(ctx, `SELECT name, rule_profile_id FROM devices WHERE id=?`, deviceID).Scan(&devName, &pid)
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("%w: device %d", ErrNotFound, deviceID)
		}
		if err != nil {
			return err
		}
		if !pid.Valid {
			return copyErr("no_rule_profile", "这台设备还没有选规则方案")
		}
		src, err := getRuleProfileQ(ctx, tx, pid.Int64)
		if err != nil {
			return err
		}
		if src.Private() {
			return copyErr("already_private", "这台设备用的已经是它专用的规则方案")
		}
		var stale int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM rule_profiles WHERE owner_device_id=?`, deviceID).Scan(&stale); err != nil {
			return err
		}
		if stale > 0 { // never happens: a copy the device no longer uses is deleted
			return copyErr("already_private", "这台设备已经有一份专用的规则方案")
		}
		name, err := privateProfileName(src.Name, devName, profileNameTaken(ctx, tx, 0))
		if err != nil {
			return err
		}
		groups, err := encodeGroups(src.Groups)
		if err != nil {
			return err
		}
		t := fmtTime(now())
		res, err := tx.ExecContext(ctx, `INSERT INTO rule_profiles (name, inherit_global, final_target, created_at, updated_at,
			exclude_global, "groups", geoip_no_resolve, owner_device_id, copied_from_id, copied_from_name, copied_at)
			VALUES (?,?,?,?,?,?,?,?,?,?,?,?)`,
			name, b2i(src.InheritGlobal), src.FinalTarget, t, t, encodeIDs(src.ExcludeGlobal), groups, b2i(src.GeoIPNoResolve),
			deviceID, src.ID, src.Name, t)
		if err != nil {
			return mapUniqueName(err, "规则方案", name)
		}
		id, err := res.LastInsertId()
		if err != nil {
			return err
		}
		if err := writeProfileRules(ctx, tx, id, src.Rules); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE devices SET rule_profile_id=?, updated_at=? WHERE id=?`, id, t, deviceID); err != nil {
			return err
		}
		out, err = getRuleProfileQ(ctx, tx, id)
		return err
	})
	return out, err
}

// devicePrivateQ returns the private copy device deviceID uses.
// ErrNotFound (device); ProfileCopyError not_private.
func devicePrivateQ(ctx context.Context, q queryer, deviceID int64) (model.RuleProfile, error) {
	var pid sql.NullInt64
	err := q.QueryRowContext(ctx, `SELECT rule_profile_id FROM devices WHERE id=?`, deviceID).Scan(&pid)
	if errors.Is(err, sql.ErrNoRows) {
		return model.RuleProfile{}, fmt.Errorf("%w: device %d", ErrNotFound, deviceID)
	}
	if err != nil {
		return model.RuleProfile{}, err
	}
	notPrivate := copyErr("not_private", "这台设备没有专用的规则方案")
	if !pid.Valid {
		return model.RuleProfile{}, notPrivate
	}
	p, err := getRuleProfileQ(ctx, q, pid.Int64)
	if err != nil {
		return p, err
	}
	if p.OwnerDeviceID == nil || *p.OwnerDeviceID != deviceID {
		return model.RuleProfile{}, notPrivate
	}
	return p, nil
}

// DevicePrivateProfile (v0.32) returns the private copy device deviceID
// uses (ErrNotFound; ProfileCopyError not_private).
func (s *Store) DevicePrivateProfile(ctx context.Context, deviceID int64) (model.RuleProfile, error) {
	return devicePrivateQ(ctx, s.db, deviceID)
}

// RecopyDeviceProfile (v0.32) overwrites device deviceID's private copy with
// the current content of the shared profile it came from (name and owner
// kept). Errors: ErrNotFound; ProfileCopyError not_private /
// source_deleted.
func (s *Store) RecopyDeviceProfile(ctx context.Context, deviceID int64) (model.RuleProfile, error) {
	var out model.RuleProfile
	err := s.write(ctx, func(tx *sql.Tx) error {
		cp, err := devicePrivateQ(ctx, tx, deviceID)
		if err != nil {
			return err
		}
		if cp.CopiedFromID == nil {
			return copyErr("source_deleted", "原来的规则方案「%s」已经删除，不能重新复制", cp.CopiedFromName)
		}
		src, err := getRuleProfileQ(ctx, tx, *cp.CopiedFromID)
		if err != nil {
			return err
		}
		groups, err := encodeGroups(src.Groups)
		if err != nil {
			return err
		}
		t := fmtTime(now())
		if _, err := tx.ExecContext(ctx, `UPDATE rule_profiles SET inherit_global=?, final_target=?, exclude_global=?, "groups"=?,
			geoip_no_resolve=?, copied_from_name=?, copied_at=?, updated_at=? WHERE id=?`,
			b2i(src.InheritGlobal), src.FinalTarget, encodeIDs(src.ExcludeGlobal), groups, b2i(src.GeoIPNoResolve),
			src.Name, t, t, cp.ID); err != nil {
			return err
		}
		if err := writeProfileRules(ctx, tx, cp.ID, src.Rules); err != nil {
			return err
		}
		out, err = getRuleProfileQ(ctx, tx, cp.ID)
		return err
	})
	return out, err
}

// RevertDeviceProfile (v0.32) switches device deviceID back to the shared
// profile its private copy came from and deletes the copy (its rules
// cascade). It returns the deleted copy's id and the profile id now used.
// Errors: ErrNotFound; ProfileCopyError not_private / source_deleted.
func (s *Store) RevertDeviceProfile(ctx context.Context, deviceID int64) (deletedID, profileID int64, err error) {
	err = s.write(ctx, func(tx *sql.Tx) error {
		cp, err := devicePrivateQ(ctx, tx, deviceID)
		if err != nil {
			return err
		}
		if cp.CopiedFromID == nil {
			return copyErr("source_deleted", "原来的规则方案「%s」已经删除，请在上面换一个方案", cp.CopiedFromName)
		}
		if _, err := tx.ExecContext(ctx, `UPDATE devices SET rule_profile_id=?, updated_at=? WHERE id=?`,
			*cp.CopiedFromID, fmtTime(now()), deviceID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM rule_profiles WHERE id=?`, cp.ID); err != nil {
			return err
		}
		deletedID, profileID = cp.ID, *cp.CopiedFromID
		return nil
	})
	return deletedID, profileID, err
}

// checkProfileRef refuses a device whose 规则方案 does not exist (v0.32: or
// is another device's private copy; d.ID 0 = a new device).
func checkProfileRef(ctx context.Context, tx *sql.Tx, d model.Device) error {
	if d.RuleProfileID == nil {
		return nil
	}
	var name, ownerName string
	var owner sql.NullInt64
	err := tx.QueryRowContext(ctx, `SELECT p.name, p.owner_device_id, COALESCE(dv.name, '') FROM rule_profiles p
		LEFT JOIN devices dv ON dv.id = p.owner_device_id WHERE p.id=?`, *d.RuleProfileID).Scan(&name, &owner, &ownerName)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("%w: rule profile %d", ErrNotFound, *d.RuleProfileID)
	}
	if err != nil {
		return err
	}
	if owner.Valid && owner.Int64 != d.ID {
		return fmt.Errorf("%w: 规则方案「%s」是设备「%s」专用的，不能给别的设备用", ErrConflict, name, ownerName)
	}
	return nil
}

// checkSubscriberProfile refuses a device's private copy as a subscriber's
// 规则方案 (v0.32). A missing profile is left to the foreign key.
func checkSubscriberProfile(ctx context.Context, tx *sql.Tx, id *int64) error {
	if id == nil {
		return nil
	}
	var name, ownerName string
	var owner sql.NullInt64
	err := tx.QueryRowContext(ctx, `SELECT p.name, p.owner_device_id, COALESCE(dv.name, '') FROM rule_profiles p
		LEFT JOIN devices dv ON dv.id = p.owner_device_id WHERE p.id=?`, *id).Scan(&name, &owner, &ownerName)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if owner.Valid {
		return fmt.Errorf("%w: 规则方案「%s」是设备「%s」专用的，订阅用户不能用", ErrConflict, name, ownerName)
	}
	return nil
}

// settlePrivateProfile runs after device d was updated (oldName = its name
// before): a private copy it no longer uses is deleted (no orphan copies;
// the API asks first), and an automatically named copy follows a rename
// (「家用 · 旧名」 → 「家用 · 新名」; a name the user typed is kept).
func settlePrivateProfile(ctx context.Context, tx *sql.Tx, d model.Device, oldName string) error {
	var id int64
	var stored string
	err := tx.QueryRowContext(ctx, `SELECT id, copied_from_name FROM rule_profiles WHERE owner_device_id=?`, d.ID).Scan(&id, &stored)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if d.RuleProfileID == nil || *d.RuleProfileID != id {
		_, err := tx.ExecContext(ctx, `DELETE FROM rule_profiles WHERE id=?`, id)
		return err
	}
	if oldName == d.Name {
		return nil
	}
	cp, err := getRuleProfileQ(ctx, tx, id)
	if err != nil {
		return err
	}
	for _, src := range []string{stored, cp.CopiedFromName} {
		if !autoPrivateName(cp.Name, src, oldName) {
			continue
		}
		name, err := privateProfileName(src, d.Name, profileNameTaken(ctx, tx, id))
		if err != nil {
			return err
		}
		// updated_at moves too: an editor opened before the rename then
		// asks before writing the old name back
		_, err = tx.ExecContext(ctx, `UPDATE rule_profiles SET name=?, updated_at=? WHERE id=?`, name, fmtTime(now()), id)
		return err
	}
	return nil
}

// privateSuffix is the 「（设备 X 专用）」 a label of a private copy gets.
func privateSuffix(p model.RuleProfile) string {
	if !p.Private() {
		return ""
	}
	return "（设备 " + p.OwnerDeviceName + " 专用）"
}
