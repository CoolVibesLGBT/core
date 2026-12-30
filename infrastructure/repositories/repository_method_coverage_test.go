package repositories

import (
	"reflect"
	"sort"
	"strings"
	"testing"
)

var repositoryTypes = map[string]reflect.Type{
	"BroadcastGiftRepository":  reflect.TypeOf((*BroadcastGiftRepository)(nil)),
	"ReferralRewardRepository": reflect.TypeOf((*ReferralRewardRepository)(nil)),
	"ChatRepository":           reflect.TypeOf((*ChatRepository)(nil)),
	"EngagementRepository":     reflect.TypeOf((*EngagementRepository)(nil)),
	"FriendshipRepository":     reflect.TypeOf((*FriendshipRepository)(nil)),
	"ListingRepository":        reflect.TypeOf((*ListingRepository)(nil)),
	"MatchesRepository":        reflect.TypeOf((*MatchesRepository)(nil)),
	"MediaRepository":          reflect.TypeOf((*MediaRepository)(nil)),
	"ModerationRepository":     reflect.TypeOf((*ModerationRepository)(nil)),
	"NewsRepository":           reflect.TypeOf((*NewsRepository)(nil)),
	"NotificationRepository":   reflect.TypeOf((*NotificationRepository)(nil)),
	"PaymentRepository":        reflect.TypeOf((*PaymentRepository)(nil)),
	"PlaceRepository":          reflect.TypeOf((*PlaceRepository)(nil)),
	"PostRepository":           reflect.TypeOf((*PostRepository)(nil)),
	"PrivatePhotoRepository":   reflect.TypeOf((*PrivatePhotoRepository)(nil)),
	"SitemapRepository":        reflect.TypeOf((*SitemapRepository)(nil)),
	"SystemRepository":         reflect.TypeOf((*SystemRepository)(nil)),
	"UserRepository":           reflect.TypeOf((*UserRepository)(nil)),
}

// This matrix is intentionally exhaustive for exported repository methods.
// When a repository method is added or removed, this test forces the test
// coverage plan to be updated in the same change.
var repositoryMethodCoverage = map[string]string{
	"BroadcastGiftRepository":  "StartBroadcastSession ChangeBroadcastSession FindBroadcastSession SendBroadcastGift",
	"ReferralRewardRepository": "ListReferralRewards ReviewReferralReward",
	"FriendshipRepository":     "RequestFriendship ChangeFriendship ListFriendships FindFriendship",
	"ChatRepository": strings.Join([]string{
		"AddMessageToChat", "AddParticipant", "CreateChat", "CreateGroupChat", "CreateGroupChatWithAvatar", "UpdateGroup", "ExportGroupInvite", "PreviewGroup", "JoinGroup", "CreatePrivateChat", "DB",
		"DeleteChat", "DeleteChatForAll", "DeleteChatForUser", "DeleteChatHistoryForAll", "DeleteChatHistoryForUser",
		"DeleteMessage", "DeleteMessageForAll", "DeleteMessageForUser", "EditMessage", "ExpireMessages", "ForwardMessages", "OpenMessage", "GetChatByID", "GetChatByIDWithoutRelations",
		"GetChatsByUserID", "GetChatsByUserIDW", "GetChatsByUserIDWithCursor", "GetMessagesByChatID", "ListChats", "ListPublicGroups", "ListChatMessages",
		"GetMessagesByChatIDWithCursor", "GetMessageReaders", "GetParticipants", "GetPrivateChatBetweenUsers", "GetUserChatIDsByUserPublicID",
		"ListPinnedMessages", "ListScheduledMessages", "MarkChatMessageRead", "Node", "NotifyChatParticipants", "PinMessage", "PublishScheduledMessages", "RemoveParticipant", "SendScheduledNow", "SendTypingEvent", "SetChatMuted",
		"UnpinMessage",
	}, " "),
	"EngagementRepository": strings.Join([]string{
		"AddEngagement", "AddTip", "ApplyReciprocalUserInteraction", "CreateEngagementDetail", "DB", "GetEngagement", "GetEngagementDetails",
		"GetEngagementDetailsWithCursor", "GetEngagements", "HasUserEngaged",
		"RecordViewOnce", "RemoveEngagementDetail", "ToggleEngagement", "SocialNotificationsTransactional",
	}, " "),
	"ListingRepository": strings.Join([]string{
		"Create", "GetClassified", "GetJobOffers", "GetJobSearches",
	}, " "),
	"MatchesRepository": strings.Join([]string{
		"GetLikesAfter", "GetMatchesAfter", "GetPassesAfter", "GetUnseenUsers", "RecordView", "RemoveMatch",
	}, " "),
	"MediaRepository": strings.Join([]string{
		"AddMedia", "CanViewPostMedia", "CanViewUserProfile", "ClaimNextPendingMedia", "FindMediaAccessPrincipal", "FindMediaFileAccess", "GenerateStoragePath",
		"IsActiveChatParticipant", "HasVisibleChatFileAccess", "IsPublicGroupAvatar", "MakeSureDirectoryPathExists", "MakeVideoVariant", "Node", "ProcessClaimedMedia",
		"RequeueStaleProcessing", "SaveUploadedFile",
	}, " "),
	"NewsRepository": strings.Join([]string{
		"Categories", "Category", "Create", "DB", "Get", "GetNews", "IsNewsExists", "MediaRepo", "Node",
		"NotificationRepo", "PostRepo", "UserRepo",
	}, " "),
	"NotificationRepository": strings.Join([]string{
		"CreateNotification", "DB", "FetchAndMarkShownNotifications", "GetAllSubscriptions", "MarkNotificationAsRead",
		"Node", "NotifyPrivatePhotoAccessRequested", "NotifyPrivatePhotoAccessResponded", "SendNotificationToUser", "ProcessNextNotification", "SetInboxPublisher",
	}, " "),
	"PaymentRepository": strings.Join([]string{
		"PremiumAccount", "PremiumOwner", "SavePremium", "SaveGatewayEvent", "SaveDestination", "SetWalletPublisher", "Crypto", "DB", "GooglePay", "IBAN", "Node", "ProcessPayment", "Transactions", "ReserveWithdrawal", "RecordWithdrawal", "ClaimWithdrawal", "SetWalletGuard", "DispatchPayout", "WalletSecurity",
	}, " "),
	"PlaceRepository": strings.Join([]string{
		"Create", "DB", "ExistsBySourceAndPlaceSourceID", "GetNearByPlaces", "GetPlaceByID", "GetPlacesCategories",
		"MediaRepo", "Node", "NotificationRepo", "PostRepo", "UserRepo",
	}, " "),
	"PostRepository": strings.Join([]string{
		"Banana", "Bookmark", "ClusterExists", "CreateCluster", "CreateContentablePost", "CreateEvent", "CreatePillar",
		"CreatePoll", "CreatePost", "CreateSynonym", "DB", "Delete", "Dislike", "ExistsBySlug", "FindClusterBySlug",
		"FetchPublicTimeline", "FetchPublicTimelineVibes", "FetchPublicUserMedia", "FetchPublicUserPostCollection", "FetchPublicUserPostReplies", "FetchPublicUserPosts",
		"FindPublicPostByIDIncludingUnpublished", "FetchPublicPostsByKind", "FindPostByPublicID", "FindPostsByKind", "FindPublicPostByID", "FindPublicPostByPublicID", "FindPublicPostBySlug",
		"GetCluster", "GetClusters", "GetOrCreateCluster", "GetOrCreatePillar",
		"GetOrCreateSynonym", "GetPillarBySlug", "GetPillars", "GetPillarsWithClusters", "GetPillarsWithClustersWithSlug",
		"GetPostByID", "GetPostByIDEx", "GetPostByIDIncludingUnpublished", "GetPostByIDWithoutRelations", "GetPostByPublicID", "GetPostBySlug",
		"GetPostsByKind", "GetRecentHashtags", "GetSynonym", "GetTimeline", "GetTimelineVibes", "GetUserMedias",
		"GetUserPostReplies", "GetUserPosts", "Like", "Node", "PillarExistsBySlug", "Report", "SearchPublicPosts", "SendNotification", "SetEventRSVP",
		"SynonymExists", "Tip", "View", "Vote",
	}, " "),
	"PrivatePhotoRepository": strings.Join([]string{
		"SocialNotificationsTransactional",
		"AddPrivatePhoto", "ArePrivatePhotoUsersBlocked", "CanViewUserProfile", "CountPrivatePhotos", "DeletePrivatePhoto", "IsPrivatePhotoOwnerPremium", "ListProfilePhotos", "MoveProfilePhoto",
		"FindPrivatePhotoAccessByPublicID", "FindPrivatePhotoUserByID", "FindPrivatePhotoUserByPublicID", "GetPrivatePhotoAccess",
		"HasApprovedPrivatePhotoAccess", "ListPrivatePhotoAccessRequests", "ListPrivatePhotos",
		"RequestPrivatePhotoAccess", "RespondPrivatePhotoAccess", "RevokePrivatePhotoAccess", "GrantPrivatePhotoAccess",
		"RevokePrivatePhotoAccessBetween",
	}, " "),
	"ModerationRepository": strings.Join([]string{
		"FetchReports", "ResolveReport", "SetPostPublished",
	}, " "),
	"SitemapRepository": strings.Join([]string{
		"BuildNewsSitemap", "BuildPostSitemap", "CountPublishedPosts", "DB", "GenerateCategoriesSitemap",
		"GenerateClusterSitemap", "GenerateImageSitemap", "GenerateNewsSitemap", "GeneratePostSitemap",
		"GenerateSitemapIndex", "GenerateVideoSitemap", "GetLatestNewsPosts", "GetSitemapPosts",
	}, " "),
	"SystemRepository": strings.Join([]string{
		"GetEventKinds", "GetPaymentMethod", "GetPreferences", "GetReportKinds", "GetVapidPublicKey", "SaveVapidSubscription",
	}, " "),
	"UserRepository": strings.Join([]string{
		"AddBalance", "AddReferral", "CheckIn", "Create", "CreateRegisteredUser", "DB", "DeleteUser", "ExistsByEmail", "ExistsByNameOrMail", "ExistsByUsername", "FetchLiveUsers",
		"FetchNearbyUsers", "FetchPublicUserProfile", "FetchUserNotifications", "FindBroadcastUser", "GEOIPDB", "GetByID", "GetByNameOrMailWithoutRelations", "CanViewUserProfile", "FetchUserProfileForViewer",
		"GetBySubscriptionSourceID", "GetByUserNameOrEmailOrUsername", "GetEngagementRepository", "GetLocationFromIP",
		"GetPreferences", "GetSessionUserByPublicID", "RevokeSession", "GetUserByNameOrEmailOrNickname",
		"GetUserByPublicIdWithoutRelations", "GetUserByUUIDdWithoutRelations", "GetUserUUIDByPublicID",
		"GetUsersStartingWith", "Login", "LoginViaToken", "Node", "ResetBotBroadcastPresence", "SearchPublicUsers", "SearchUsers", "TestUser", "UpdateBroadcastState",
		"UpdateLocation", "UpdateUser", "UpdateUserProfile", "Report", "UpdateUserSocket", "UpsertLocation", "UpsertUserPreference",
	}, " "),
}

func TestRepositoryMethodCoverageMatrixIsCurrent(t *testing.T) {
	for repoName, repoType := range repositoryTypes {
		t.Run(repoName, func(t *testing.T) {
			wantRaw, ok := repositoryMethodCoverage[repoName]
			if !ok {
				t.Fatalf("missing coverage entry for %s", repoName)
			}

			got := exportedMethodNames(repoType)
			want := strings.Fields(wantRaw)
			sort.Strings(want)

			if strings.Join(got, ",") != strings.Join(want, ",") {
				t.Fatalf("repository method coverage matrix is stale for %s\nwant: %v\ngot:  %v", repoName, want, got)
			}
		})
	}

	for repoName := range repositoryMethodCoverage {
		if _, ok := repositoryTypes[repoName]; !ok {
			t.Fatalf("coverage entry %s does not match a registered repository type", repoName)
		}
	}
}

func exportedMethodNames(repoType reflect.Type) []string {
	methods := make([]string, 0, repoType.NumMethod())
	for i := 0; i < repoType.NumMethod(); i++ {
		methods = append(methods, repoType.Method(i).Name)
	}
	sort.Strings(methods)
	return methods
}
