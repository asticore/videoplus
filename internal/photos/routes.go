package photos

import (
	"net/http"

	"github.com/asticore/videoplus/internal/httpx"
)

func (s *service) routes() []httpx.Route {
	const get, post, put, del = http.MethodGet, http.MethodPost, http.MethodPut, http.MethodDelete
	const base = "/api/photos/"
	out := []httpx.Route{
		{Method: get, Path: base + "timeline", Access: httpx.User, Summary: "Count photos for each month", Resp: []Month{}, Handle: s.handleTimeline},
		{Method: get, Path: base + "items", Access: httpx.User, Summary: "List photos, newest first", Resp: PhotoPage{}, Handle: s.handleList},
		{Method: get, Path: base + "items/{id}", Access: httpx.User, Summary: "Get everything known about a photo", Resp: Detail{}, Handle: s.handleDetail},
		{Method: get, Path: base + "items/{id}/thumb/{size}", Access: httpx.User, Summary: "Get a small or large picture of a photo", Handle: s.handleThumb},
		{Method: get, Path: base + "items/{id}/original", Access: httpx.User, Summary: "Download the original file", Handle: s.handleOriginal},
		{Method: get, Path: base + "items/{id}/motion", Access: httpx.User, Summary: "Get the video of a Live Photo", Handle: s.handleMotion},
		{Method: put, Path: base + "items", Access: httpx.User, Summary: "Change the date, place, description or favorite mark of photos", Req: Edit{}, Handle: s.handleEdit},

		{Method: get, Path: base + "search", Access: httpx.User, Summary: "Search photos in plain language", Resp: Found{}, Handle: s.handleSearch},
		{Method: get, Path: base + "memories", Access: httpx.User, Summary: "Get photos from this day in earlier years", Resp: []Memory{}, Handle: s.handleMemories},
		{Method: get, Path: base + "cameras", Access: httpx.User, Summary: "List cameras with photos", Resp: []Camera{}, Handle: s.handleCameras},
		{Method: get, Path: base + "places", Access: httpx.User, Summary: "List countries and cities with photos", Resp: []Place{}, Handle: s.handlePlaces},
		{Method: get, Path: base + "tags", Access: httpx.User, Summary: "List what AI saw in photos", Resp: []Tagged{}, Handle: s.handleTags},
		{Method: get, Path: base + "people", Access: httpx.User, Summary: "List people in photos", Resp: []Person{}, Handle: s.handlePeople},
		{Method: put, Path: base + "people/{id}", Access: httpx.User, Summary: "Name, hide or merge people", Req: PersonInput{}, Handle: s.handleEditPerson},
		{Method: get, Path: base + "people/{id}/picture", Access: httpx.User, Summary: "Get a picture of someone's face", Handle: s.handlePersonPicture},
		{Method: put, Path: base + "faces/{id}", Access: httpx.User, Summary: "Say who a face is", Req: FaceInput{}, Handle: s.handleFace},

		{Method: get, Path: base + "map", Access: httpx.User, Summary: "Group photos by place for the map", Resp: Spots{}, Handle: s.handleMap},
		{Method: get, Path: base + "map/towns", Access: httpx.User, Summary: "Name the largest towns in view, or find a town", Resp: []Label{}, Handle: s.handleLabels},
		{Method: get, Path: base + "map/source", Access: httpx.User, Summary: "Get the map source", Resp: MapSource{}, Handle: s.handleMapSource},
		{Method: put, Path: base + "map/source", Access: httpx.Admin, Summary: "Choose the map source", Req: MapSource{}, Resp: MapSource{}, Handle: s.handleSetMapSource},
		{Method: get, Path: base + "map/tiles/{z}/{x}/{y}", Access: httpx.User, Summary: "Get a map tile through this server", Handle: s.handleTile},

		{Method: get, Path: base + "spaces", Access: httpx.User, Summary: "List personal and shared photo spaces", Resp: []Space{}, Handle: s.handleSpaces},
		{Method: post, Path: base + "spaces/mine", Access: httpx.User, Summary: "Start your personal space", Resp: []Space{}, Handle: s.handleMine},
		{Method: put, Path: base + "spaces/mine/partners", Access: httpx.User, Summary: "Choose who can see your personal space", Req: Partners{}, Handle: s.handlePartners},
		{Method: get, Path: base + "accounts", Access: httpx.User, Summary: "List accounts to share with", Resp: []Named{}, Handle: s.handleAccounts},

		{Method: get, Path: base + "albums", Access: httpx.User, Summary: "List your albums and those shared with you", Resp: []Album{}, Handle: s.handleAlbums},
		{Method: post, Path: base + "albums", Access: httpx.User, Summary: "Make an album", Req: AlbumInput{}, Resp: Album{}, Handle: s.handleNewAlbum},
		{Method: get, Path: base + "albums/{id}", Access: httpx.User, Summary: "Get an album", Resp: Album{}, Handle: s.handleAlbum},
		{Method: put, Path: base + "albums/{id}", Access: httpx.User, Summary: "Change an album", Req: AlbumInput{}, Resp: Album{}, Handle: s.handleEditAlbum},
		{Method: del, Path: base + "albums/{id}", Access: httpx.User, Summary: "Delete an album and keep its photos", Handle: s.handleDeleteAlbum},
		{Method: post, Path: base + "albums/{id}/items", Access: httpx.User, Summary: "Add photos to an album", Req: IDs{}, Handle: s.handleAlbumAdd},
		{Method: post, Path: base + "albums/{id}/remove", Access: httpx.User, Summary: "Take photos out of an album", Req: IDs{}, Handle: s.handleAlbumRemove},
		{Method: put, Path: base + "albums/{id}/members", Access: httpx.User, Summary: "Choose who can see an album", Req: Members{}, Resp: Album{}, Handle: s.handleMembers},
		{Method: get, Path: base + "albums/{id}/links", Access: httpx.User, Summary: "List the public links of an album", Resp: []Link{}, Handle: s.handleLinks},
		{Method: post, Path: base + "albums/{id}/links", Access: httpx.User, Summary: "Make a public link to see an album or send photos to it", Req: LinkInput{}, Resp: []Link{}, Handle: s.handleNewLink},
		{Method: del, Path: base + "albums/{id}/links/{link}", Access: httpx.User, Summary: "Stop a public link", Resp: []Link{}, Handle: s.handleDeleteLink},

		{Method: get, Path: base + "link/{token}", Access: httpx.Public, Summary: "Open a public link", Handle: s.handleLinkPage},
		{Method: get, Path: base + "link/{token}/items", Access: httpx.Public, Summary: "List what a public link shows", Resp: LinkPage{}, Handle: s.handleLinkItems},
		{Method: get, Path: base + "link/{token}/thumb/{id}/{size}", Access: httpx.Public, Summary: "Get a picture through a public link", Handle: s.handleLinkThumb},
		{Method: get, Path: base + "link/{token}/video/{id}", Access: httpx.Public, Summary: "Get a video through a public link", Handle: s.handleLinkVideo},
		{Method: put, Path: base + "link/{token}/upload", Access: httpx.Public, Summary: "Send a photo through a public link", Resp: Uploaded{}, Handle: s.handleLinkUpload},

		{Method: post, Path: base + "uploads/check", Access: httpx.User, Summary: "Find out which files are safely saved here", Req: CheckInput{}, Resp: []Checked{}, Handle: s.handleCheck},
		{Method: put, Path: base + "uploads", Access: httpx.User, Summary: "Save a photo or video in your personal space", Resp: Uploaded{}, Handle: s.handleUpload},

		{Method: post, Path: base + "trash", Access: httpx.User, Summary: "Move photos to the bin", Req: IDs{}, Handle: s.handleTrash},
		{Method: post, Path: base + "trash/restore", Access: httpx.User, Summary: "Put photos back from the bin", Req: IDs{}, Handle: s.handleRestore},
		{Method: post, Path: base + "trash/delete", Access: httpx.User, Summary: "Delete photos in the bin for good", Req: IDs{}, Handle: s.handleEmpty},
		{Method: get, Path: base + "similar", Access: httpx.User, Summary: "Find duplicates and similar photos", Resp: []Similar{}, Handle: s.handleSimilar},
		{Method: post, Path: base + "similar/keep", Access: httpx.User, Summary: "Keep a group of similar photos", Req: IDs{}, Handle: s.handleReviewed},

		{Method: get, Path: base + "storage", Access: httpx.Admin, Summary: "Get the folder for personal photos", Resp: Storage{}, Handle: s.handleStorage},
		{Method: put, Path: base + "storage", Access: httpx.Admin, Summary: "Choose the folder for personal photos of accounts that have none yet", Req: Storage{}, Resp: Storage{}, Handle: s.handleSetStorage},
		{Method: get, Path: base + "import", Access: httpx.Admin, Summary: "See how the last import went", Resp: ImportState{}, Handle: s.handleImport},
		{Method: post, Path: base + "import", Access: httpx.Admin, Summary: "Copy photos from a folder, a zip file or Immich", Req: ImportInput{}, Resp: ImportState{}, Handle: s.handleStartImport},
		{Method: get, Path: base + "ai", Access: httpx.Admin, Summary: "Get the AI settings and progress", Resp: AIState{}, Handle: s.handleAI},
		{Method: put, Path: base + "ai", Access: httpx.Admin, Summary: "Change the AI settings", Req: AISettings{}, Resp: AIState{}, Handle: s.handleSetAI},
		{Method: del, Path: base + "ai", Access: httpx.Admin, Summary: "Remove AI and everything it found", Resp: AIState{}, Handle: s.handleForgetAI},
	}
	for _, m := range davMethods {
		out = append(out, httpx.Route{Method: m, Path: davPath + "{path...}", Access: httpx.Public, Summary: "Back up photos from an app that uses WebDAV", Handle: s.handleDAV})
	}
	return out
}
