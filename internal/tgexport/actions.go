package tgexport

import "slices"

// actionKeys lists, for each "action" of a service message, the keys that
// come with it in the order Telegram Desktop writes them (after "actor",
// "actor_id" and "action", before "text"). Not every key is there every
// time: "duration_seconds" only for a call that connected, and so on.
//
// Value shapes worth knowing: names ("members", "inviter", "new_creator",
// "bot", "peer_name", "boost_peer_name", "from", "to") are a string or null
// (NameOrNull, Names); peer ids ("from_id", "to_id", "peer_id",
// "boost_peer_id") are strings like "user123"; "message_id",
// "game_message_id" and "invoice_message_id" are numbers; the three
// "price_*" keys are strings; "completed" and "incompleted" are one-line
// arrays (InlineArray); "items" is TodoItems; "gift_text" is text as "text"
// is; "peers" is an array of numbers inside a string (Stringified); the
// photo keys are (*Photo).Fields.
var actionKeys = map[string][]string{
	"create_group":                      {"title", "members"},
	"edit_group_title":                  {"title"},
	"edit_group_photo":                  {"photo", "photo_file_size", "width", "height", "media_spoiler"},
	"delete_group_photo":                nil,
	"invite_members":                    {"members"},
	"remove_members":                    {"members"},
	"join_group_by_link":                {"inviter"},
	"create_channel":                    {"title"},
	"migrate_to_supergroup":             nil,
	"migrate_from_group":                {"title"},
	"pin_message":                       {"message_id"},
	"clear_history":                     nil,
	"score_in_game":                     {"game_message_id", "score"},
	"send_payment":                      {"amount", "currency", "invoice_message_id", "recurring"},
	"phone_call":                        {"duration_seconds", "discard_reason"},
	"conference_call":                   {"duration_seconds", "is_active", "is_missed"},
	"take_screenshot":                   nil,
	"attach_menu_bot_allowed":           nil,
	"web_app_bot_allowed":               nil,
	"allow_sending_messages":            {"reason_app_id", "reason_app_name", "reason_domain"},
	"send_passport_values":              {"values"},
	"joined_telegram":                   nil,
	"proximity_reached":                 {"from", "from_id", "to", "to_id", "distance"},
	"requested_phone_number":            nil,
	"group_call":                        {"duration"},
	"invite_to_group_call":              {"members"},
	"set_messages_ttl":                  {"period"},
	"group_call_scheduled":              {"schedule_date"},
	"edit_chat_theme":                   {"emoticon"},
	"join_group_by_request":             nil,
	"join_group_via_community":          {"community_id"},
	"send_webview_data":                 {"button_text"},
	"send_premium_gift":                 {"cost", "days"},
	"topic_created":                     {"title"},
	"topic_edit":                        {"new_title", "new_icon_emoji_id"},
	"suggest_profile_photo":             {"photo", "photo_file_size", "width", "height", "media_spoiler"},
	"requested_peer":                    {"button_id", "peers"},
	"gift_code_prize":                   {"gift_code", "boost_peer_id", "days", "unclaimed", "via_giveaway"},
	"giveaway_launch":                   nil,
	"giveaway_results":                  {"winners", "unclaimed", "stars"},
	"set_chat_wallpaper":                {"message_id"},
	"set_same_chat_wallpaper":           {"message_id"},
	"boost_apply":                       {"boosts"},
	"refunded_payment":                  {"amount", "currency", "peer_name", "peer_id", "charge_id"},
	"send_stars_gift":                   {"cost", "amount_whole", "amount_nano"},
	"send_ton_gift":                     {"cost", "amount_whole", "amount_nano"},
	"stars_prize":                       {"boost_peer_id", "boost_peer_name", "stars", "is_unclaimed", "giveaway_msg_id", "transaction_id"},
	"star_gift_purchase_offer":          {"gift_id", "price_amount_whole", "price_amount_nano", "price_currency", "expires", "accepted", "declined"},
	"star_gift_purchase_offer_declined": {"gift_id", "price_amount_whole", "price_amount_nano", "price_currency", "expired"},
	"send_star_gift":                    {"gift_id", "stars", "is_limited", "is_anonymous", "gift_text"},
	"paid_messages_refund":              {"messages_count", "stars_count"},
	"paid_messages_price_change":        {"price_stars", "is_broadcast_messages_allowed"},
	"todo_completions":                  {"completed", "incompleted"},
	"todo_append_tasks":                 {"items"},
	"poll_append_answer":                {"option"},
	"poll_delete_answer":                {"option"},
	"process_suggested_post":            {"rejected", "comment", "price_amount_whole", "price_amount_nano", "price_currency", "scheduled_date"},
	"suggested_post_success":            {"price_amount_whole", "price_amount_nano", "price_currency"},
	"suggested_post_refund":             {"user_initiated"},
	"suggest_birthday":                  {"day", "month", "year"},
	"no_forwards_toggle":                {"new_value"},
	"no_forwards_request":               {"expired", "new_value"},
	"new_creator_pending":               {"new_creator"},
	"change_creator":                    {"new_creator"},
	"managed_bot_created":               {"bot"},
	"gram_transfer":                     {"amount_whole", "amount_nano", "peer_address", "transaction_id", "comment_encrypted", "encrypted_comment_base64", "comment", "onramp_provider_name"},
	"ton_connect_request":               {"session_id", "expires", "topic", "trace_id", "accepted", "declined"},
	"no_paid_messages_token_used":       nil,
	"bot_invite":                        {"inviter"},
	// A service message of free text has no "action" at all.
	"": {"information_text"},
}

// ActionKeys is the keys a service message with this "action" can carry, in
// the order they are written, and whether the action is one Telegram
// Desktop writes.
func ActionKeys(action string) ([]string, bool) {
	keys, ok := actionKeys[action]
	return slices.Clone(keys), ok
}

// sortedActionFields puts an action's fields in the order of its keys;
// fields that are not among them follow, in the order given.
func sortedActionFields(action string, fields []Field) []Field {
	keys := actionKeys[action]
	rank := func(f Field) int {
		if i := slices.Index(keys, f.Key); i >= 0 {
			return i
		}
		return len(keys)
	}
	out := slices.Clone(fields)
	slices.SortStableFunc(out, func(a, b Field) int { return rank(a) - rank(b) })
	return out
}
