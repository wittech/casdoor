package main

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"fmt"
	"time"

	"github.com/casdoor/casdoor/cred"
	"github.com/casdoor/casdoor/util"
)

func createMobileApplication(ctx context.Context, tx *sql.Tx, clientId string) error {
	var database, schema string
	if err := tx.QueryRowContext(ctx, `SELECT current_database(),current_schema()`).Scan(&database, &schema); err != nil {
		return err
	}
	if database != "casdoor" || schema != "public" {
		return fmt.Errorf("target must be the inspected casdoor/public database")
	}
	if _, err := tx.ExecContext(ctx, `SET LOCAL lock_timeout='5s'; SET LOCAL statement_timeout='15s'; LOCK TABLE public.application IN SHARE ROW EXCLUSIVE MODE`); err != nil {
		return err
	}
	var count int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM public.application WHERE client_id=$1 OR (owner='admin' AND name='app-mobile')`, clientId).Scan(&count); err != nil {
		return err
	}
	if count != 0 {
		return fmt.Errorf("client ID or application name already exists; no changes made")
	}
	var ready bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM public.organization WHERE owner='admin' AND name='organization_hn' AND NOT coalesce(disable_signin,false)) AND EXISTS(SELECT 1 FROM public.cert WHERE owner='admin' AND name='cert-built-in' AND coalesce(certificate,'')<>'' AND coalesce(private_key,'')<>'') AND EXISTS(SELECT 1 FROM public.application WHERE owner='admin' AND name='privchat-verification' AND organization='organization_hn')`).Scan(&ready); err != nil {
		return err
	}
	if !ready {
		return fmt.Errorf("business organization, template or signing certificate is unavailable")
	}
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		return err
	}
	result, err := tx.ExecContext(ctx, `INSERT INTO public.application (
		owner,name,created_time,display_name,description,category,type,organization,cert,
		client_id,client_secret,homepage_url,enable_password,enable_code_signin,enable_sign_up,disable_self_signup,
		disable_signin,disable_refresh_rotation,expire_in_hours,refresh_expire_in_hours,
		token_format,token_signing_method,token_group_format,scopes,grant_types,signin_methods,
		providers,redirect_uris,is_shared,external_users,external_groups,ip_restriction,ip_whitelist,
		failed_signin_limit,failed_signin_frozen_time,code_resend_timeout,cookie_expire_in_hours,
		logo,logo_dark,title,favicon,signin_items,signup_items,theme_data,token_fields,token_attributes
	) SELECT 'admin','app-mobile',$1,'移动端统一登录','Android / iOS / HarmonyOS 统一登录入口',
		category,type,'organization_hn','cert-built-in',$2,$3,'https://jarwin.aigjy.com',
		true,false,false,true,false,false,1,168,'JWT','RS256','ID',
		'[{"name":"openid","displayName":"OpenID"},{"name":"profile","displayName":"Profile"}]',
		'["password","refresh_token"]','[{"name":"Password","displayName":"密码登录","rule":"All"}]',
		'[]','[]',false,'[]','[]','','',5,15,60,24,
		logo,logo_dark,'移动端统一登录',favicon,signin_items,signup_items,theme_data,'[]','[]'
		FROM public.application WHERE owner='admin' AND name='privchat-verification'`, time.Now().UTC().Format(time.RFC3339), clientId, hex.EncodeToString(secret))
	if err != nil {
		return err
	}
	if count, err := result.RowsAffected(); err != nil || count != 1 {
		return fmt.Errorf("expected exactly one application insert")
	}
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM public.application a JOIN public.organization o ON o.owner=a.owner AND o.name=a.organization WHERE a.owner='admin' AND a.name='app-mobile' AND a.client_id=$1 AND NOT a.disable_signin AND NOT a.disable_refresh_rotation AND a.expire_in_hours=1 AND a.refresh_expire_in_hours=168 AND NOT coalesce(o.disable_signin,false) AND a.cert='cert-built-in' AND length(a.client_secret)=64`, clientId).Scan(&count); err != nil {
		return err
	}
	if count != 1 {
		return fmt.Errorf("new application verification failed")
	}
	return nil
}

func createMobileTestUser(ctx context.Context, tx *sql.Tx) (string, string, error) {
	var database, schema string
	if err := tx.QueryRowContext(ctx, `SELECT current_database(),current_schema()`).Scan(&database, &schema); err != nil {
		return "", "", err
	}
	if database != "casdoor" || schema != "public" {
		return "", "", fmt.Errorf("unexpected database target")
	}
	var passwordType, organizationSalt string
	var enabled bool
	err := tx.QueryRowContext(ctx, `SELECT coalesce(password_type,''),coalesce(password_salt,''),NOT coalesce(disable_signin,false) FROM public.organization WHERE owner='admin' AND name='organization_hn'`).Scan(&passwordType, &organizationSalt, &enabled)
	if err != nil || !enabled {
		return "", "", fmt.Errorf("business organization is unavailable")
	}
	if passwordType == "" {
		passwordType = "plain"
	}
	manager := cred.GetCredManager(passwordType)
	if manager == nil {
		return "", "", fmt.Errorf("unsupported organization password type")
	}
	var applicationReady bool
	err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM public.application WHERE owner='admin' AND name='app-mobile' AND organization='organization_hn' AND client_id='b57b8f375cb55c5498423212be543d0f' AND NOT disable_signin)`).Scan(&applicationReady)
	if err != nil || !applicationReady {
		return "", "", fmt.Errorf("mobile application is unavailable")
	}
	random := make([]byte, 32)
	if _, err = rand.Read(random); err != nil {
		return "", "", err
	}
	username := "mobile_test_" + hex.EncodeToString(random[:5])
	password := hex.EncodeToString(random[5:21])
	userId := hex.EncodeToString(random[16:32])
	salt := organizationSalt
	if salt == "" {
		salt = hex.EncodeToString(random[:16])
	}
	if passwordType == "plain" {
		salt = ""
	}
	hash := manager.GetHashedPassword(password, salt)
	now := time.Now().UTC().Format(time.RFC3339)
	_, err = tx.ExecContext(ctx, `INSERT INTO public."user" (owner,name,id,display_name,type,password,password_type,password_salt,created_time,updated_time,signup_application,register_type,register_source,is_admin,is_forbidden,is_deleted,need_update_password,user_type,qr_key)
	VALUES ('organization_hn',$1,$2,'移动端联调账号','normal',$3,$4,$5,$6,$6,'app-mobile','normal','mobile-test',false,false,false,false,0,$7)`, username, userId, hash, passwordType, salt, now, hex.EncodeToString(random))
	if err != nil {
		return "", "", err
	}
	var count int
	if err = tx.QueryRowContext(ctx, `SELECT count(*) FROM public."user" WHERE owner='organization_hn' AND name=$1 AND id=$2 AND password_type=$3 AND NOT is_admin AND NOT is_forbidden AND NOT is_deleted`, username, userId, passwordType).Scan(&count); err != nil || count != 1 {
		return "", "", fmt.Errorf("test account verification failed")
	}
	return username, password, nil
}

func renameMobileTestUser(ctx context.Context, tx *sql.Tx) error {
	var database, schema string
	if err := tx.QueryRowContext(ctx, `SELECT current_database(),current_schema()`).Scan(&database, &schema); err != nil {
		return err
	}
	if database != "casdoor" || schema != "public" {
		return fmt.Errorf("unexpected database target")
	}
	if _, err := tx.ExecContext(ctx, `SET LOCAL lock_timeout='5s'; SET LOCAL statement_timeout='15s'`); err != nil {
		return err
	}
	var targetExists bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM public."user" WHERE owner='organization_hn' AND name='liuhao')`).Scan(&targetExists); err != nil {
		return err
	}
	if targetExists {
		return fmt.Errorf("liuhao already exists in organization_hn")
	}
	const oldName = "mobile_test_b979ed45c1"
	var count int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM public."user" WHERE owner='organization_hn' AND name=$1 AND register_source='mobile-test' AND NOT coalesce(is_admin,false)`, oldName).Scan(&count); err != nil || count != 1 {
		return fmt.Errorf("expected test account unavailable")
	}
	if _, err := tx.ExecContext(ctx, `UPDATE public.token SET expires_in=0 WHERE organization='organization_hn' AND "user"=$1 AND expires_in>0`, oldName); err != nil {
		return err
	}
	result, err := tx.ExecContext(ctx, `UPDATE public."user" SET name='liuhao',updated_time=$1 WHERE owner='organization_hn' AND name=$2 AND register_source='mobile-test'`, time.Now().UTC().Format(time.RFC3339), oldName)
	if err != nil {
		return err
	}
	rowsAffected, err := result.RowsAffected()
	if err != nil || rowsAffected != 1 {
		return fmt.Errorf("expected one renamed account")
	}
	return nil
}

func setMobileTestPassword(ctx context.Context, tx *sql.Tx, password string) error {
	var database, schema string
	if err := tx.QueryRowContext(ctx, `SELECT current_database(),current_schema()`).Scan(&database, &schema); err != nil {
		return err
	}
	if database != "casdoor" || schema != "public" {
		return fmt.Errorf("unexpected database target")
	}
	if _, err := tx.ExecContext(ctx, `SET LOCAL lock_timeout='5s'; SET LOCAL statement_timeout='15s'`); err != nil {
		return err
	}
	var passwordType, orgSalt string
	if err := tx.QueryRowContext(ctx, `SELECT coalesce(password_type,''),coalesce(password_salt,'') FROM public.organization WHERE owner='admin' AND name='organization_hn'`).Scan(&passwordType, &orgSalt); err != nil {
		return err
	}
	if passwordType == "" {
		passwordType = "plain"
	}
	manager := cred.GetCredManager(passwordType)
	if manager == nil {
		return fmt.Errorf("unsupported organization password type")
	}
	var userSalt string
	if err := tx.QueryRowContext(ctx, `SELECT coalesce(password_salt,'') FROM public."user" WHERE owner='organization_hn' AND name='liuhao' AND register_source='mobile-test' AND NOT coalesce(is_admin,false) FOR UPDATE`).Scan(&userSalt); err != nil {
		return fmt.Errorf("temporary test account unavailable: %w", err)
	}
	salt := orgSalt
	if salt == "" {
		salt = userSalt
	}
	if salt == "" && passwordType != "plain" {
		secret := make([]byte, 16)
		if _, err := rand.Read(secret); err != nil {
			return err
		}
		salt = hex.EncodeToString(secret)
	}
	if passwordType == "plain" {
		salt = ""
	}
	hash := manager.GetHashedPassword(password, salt)
	result, err := tx.ExecContext(ctx, `UPDATE public."user" SET password=$1,password_type=$2,password_salt=$3,updated_time=$4 WHERE owner='organization_hn' AND name='liuhao' AND register_source='mobile-test' AND NOT coalesce(is_admin,false)`, hash, passwordType, salt, time.Now().UTC().Format(time.RFC3339))
	if err != nil {
		return err
	}
	affected, err := result.RowsAffected()
	if err != nil || affected != 1 {
		return fmt.Errorf("expected exactly one updated test account")
	}
	if _, err := tx.ExecContext(ctx, `UPDATE public.token SET expires_in=0 WHERE organization='organization_hn' AND "user"='liuhao' AND expires_in>0`); err != nil {
		return err
	}
	var storedHash, storedSalt string
	if err := tx.QueryRowContext(ctx, `SELECT password,coalesce(password_salt,'') FROM public."user" WHERE owner='organization_hn' AND name='liuhao'`).Scan(&storedHash, &storedSalt); err != nil {
		return err
	}
	if !manager.IsPasswordCorrect(password, storedHash, storedSalt) {
		return fmt.Errorf("stored password verification failed")
	}
	return nil
}

func enableMobileSms(ctx context.Context, tx *sql.Tx) error {
	var database, schema string
	if err := tx.QueryRowContext(ctx, `SELECT current_database(),current_schema()`).Scan(&database, &schema); err != nil {
		return err
	}
	if database != "casdoor" || schema != "public" {
		return fmt.Errorf("unexpected database target")
	}
	if _, err := tx.ExecContext(ctx, `SET LOCAL lock_timeout='5s'; SET LOCAL statement_timeout='15s'`); err != nil {
		return err
	}
	var providerReady bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM public.provider WHERE owner='organization_hn' AND name='provider_sms_aliyun_sms' AND category='SMS' AND type='Aliyun SMS' AND coalesce(client_id,'')<>'' AND coalesce(client_secret,'')<>'' AND coalesce(sign_name,'')<>'' AND coalesce(template_code,'')<>'')`).Scan(&providerReady); err != nil {
		return err
	}
	if !providerReady {
		return fmt.Errorf("Aliyun SMS provider is not fully configured")
	}
	var providerJSON, methodJSON, grantsJSON string
	var clientId string
	if err := tx.QueryRowContext(ctx, `SELECT coalesce(providers,'[]'),coalesce(signin_methods,'[]'),coalesce(grant_types,'[]'),client_id FROM public.application WHERE owner='admin' AND name='app-mobile' AND organization='organization_hn' FOR UPDATE`).Scan(&providerJSON, &methodJSON, &grantsJSON, &clientId); err != nil {
		return err
	}
	if clientId != "b57b8f375cb55c5498423212be543d0f" || providerJSON != "[]" || methodJSON != `[{"name":"Password","displayName":"密码登录","rule":"All"}]` || grantsJSON != `["password","refresh_token"]` {
		return fmt.Errorf("application settings changed; review before enabling SMS")
	}
	const providerValue = `[{"owner":"organization_hn","name":"provider_sms_aliyun_sms","canSignIn":true,"rule":"login","countryCodes":["CN"]}]`
	const methodValue = `[{"name":"Password","displayName":"密码登录","rule":"All"},{"name":"Verification code","displayName":"短信验证码","rule":"Phone only"}]`
	const grantValue = `["password","refresh_token","urn:casdoor:params:oauth:grant-type:verification-code"]`
	result, err := tx.ExecContext(ctx, `UPDATE public.application SET providers=$1,signin_methods=$2,grant_types=$3,enable_code_signin=true WHERE owner='admin' AND name='app-mobile' AND organization='organization_hn' AND client_id=$4`, providerValue, methodValue, grantValue, clientId)
	if err != nil {
		return err
	}
	affected, err := result.RowsAffected()
	if err != nil || affected != 1 {
		return fmt.Errorf("expected one application update")
	}
	return nil
}

func bindMobileTestPhone(ctx context.Context, tx *sql.Tx) error {
	var database, schema string
	if err := tx.QueryRowContext(ctx, `SELECT current_database(),current_schema()`).Scan(&database, &schema); err != nil {
		return err
	}
	if database != "casdoor" || schema != "public" {
		return fmt.Errorf("unexpected database target")
	}
	phone, region, ok := util.GetNormalizedPhone("17782091322", "CN")
	if !ok || region != "CN" {
		return fmt.Errorf("phone normalization failed")
	}
	e164, ok := util.GetE164Number(phone, region)
	if !ok {
		return fmt.Errorf("phone E164 conversion failed")
	}
	if _, err := tx.ExecContext(ctx, `SET LOCAL lock_timeout='5s'; SET LOCAL statement_timeout='15s'; LOCK TABLE public."user" IN SHARE ROW EXCLUSIVE MODE`); err != nil {
		return err
	}
	var usedByAnother bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM public."user" WHERE (phone=$1 OR phone=$2) AND NOT (owner='organization_hn' AND name='liuhao'))`, phone, e164).Scan(&usedByAnother); err != nil {
		return err
	}
	if usedByAnother {
		return fmt.Errorf("phone already belongs to another user")
	}
	result, err := tx.ExecContext(ctx, `UPDATE public."user" SET phone=$1,country_code=$2,updated_time=$3 WHERE owner='organization_hn' AND name='liuhao' AND register_source='mobile-test' AND NOT coalesce(is_admin,false) AND (phone IS NULL OR phone='' OR phone=$1)`, phone, region, time.Now().UTC().Format(time.RFC3339))
	if err != nil {
		return err
	}
	affected, err := result.RowsAffected()
	if err != nil || affected != 1 {
		return fmt.Errorf("expected one test account update")
	}
	var storedPhone, storedRegion string
	if err := tx.QueryRowContext(ctx, `SELECT phone,country_code FROM public."user" WHERE owner='organization_hn' AND name='liuhao'`).Scan(&storedPhone, &storedRegion); err != nil {
		return err
	}
	if storedPhone != phone || storedRegion != region {
		return fmt.Errorf("stored phone verification failed")
	}
	return nil
}
